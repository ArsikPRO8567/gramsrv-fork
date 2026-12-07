package postgres

import (
        "context"
        "errors"
        "fmt"

        "github.com/jackc/pgx/v5"

        "telesrv/internal/domain"
        "telesrv/internal/store/postgres/sqlcgen"
)

// paidMessageRecipientShare — доля получателя платного сообщения
// (amount * permille / 1000). Пермилль приходит из .env
// (TELESRV_STARS_PAID_MESSAGE_COMMISSION_PERMILLE, раунд 42); 0/вне диапазона
// означает «не настроено» → серверный дефолт 850 (официальная
// stars_paid_message_commission_permille).
func paidMessageRecipientShare(permille, amount int64) int64 {
        if permille <= 0 || permille > 1000 {
                permille = domain.DefaultPaidMessageCommissionPermille
        }
        return amount * permille / 1000
}

// chargePaidMessageStarsTx списывает платное сообщение атомарно внутри транзакции
// отправки: дебет отправителя на stars, кредит получателя на net-выручку
// (stars × permille, комиссия не возвращается), обе проводки reason=paid_message.
// Достаточность баланса проверяется под FOR UPDATE; недостаток →
// domain.ErrStarsInsufficient. Вызывается только когда сообщение реально
// доставляется получателю (не self и не в блоклисте).
func (s *MessageStore) chargePaidMessageStarsTx(ctx context.Context, tx pgx.Tx, senderUserID, recipientUserID, stars int64, date int) error {
        if stars <= 0 || senderUserID == recipientUserID {
                return nil
        }
        // Блокировка балансов в фиксированном порядке (по возрастанию id) исключает
        // AB-BA дедлок при встречных отправках с платой у обеих сторон.
        first, second := senderUserID, recipientUserID
        if second < first {
                first, second = second, first
        }
        for _, uid := range []int64{first, second} {
                if _, err := tx.Exec(ctx, `SELECT 1 FROM stars_balances WHERE user_id = $1 FOR UPDATE`, uid); err != nil {
                        return fmt.Errorf("lock paid-message balances: %w", err)
                }
        }
        var senderBalance int64
        if err := tx.QueryRow(ctx, `SELECT balance FROM stars_balances WHERE user_id = $1 FOR UPDATE`, senderUserID).Scan(&senderBalance); err != nil {
                if errors.Is(err, pgx.ErrNoRows) {
                        return domain.ErrStarsInsufficient
                }
                return fmt.Errorf("read paid-message sender balance: %w", err)
        }
        if senderBalance < stars {
                return domain.ErrStarsInsufficient
        }
        if err := tx.QueryRow(ctx, `
UPDATE stars_balances
SET balance = balance - $2, updated_at = now()
WHERE user_id = $1
RETURNING balance`, senderUserID, stars).Scan(&senderBalance); err != nil {
                return fmt.Errorf("debit paid-message sender balance: %w", err)
        }
        // Обе проводки (дебет отправителя + кредит получателя) пишутся с ОДНИМ
        // публичным transaction_id (миграция 0190, раунд 30/37): клиент показывает
        // обе стороны как одну операцию перевода.
        transactionID := domain.NewStarsTransactionID(false)
        if err := insertStarsTxnWithID(ctx, tx, senderUserID, -stars, domain.StarsReasonPaidMessage,
                domain.Peer{Type: domain.PeerTypeUser, ID: recipientUserID}, date, transactionID); err != nil {
                return err
        }
        net := paidMessageRecipientShare(s.paidMessageCommissionPermille, stars)
        if net > 0 {
                if _, err := tx.Exec(ctx, `
INSERT INTO stars_balances (user_id, balance, updated_at)
VALUES ($1, $2, now())
ON CONFLICT (user_id) DO UPDATE
SET balance = stars_balances.balance + EXCLUDED.balance, updated_at = now()`, recipientUserID, net); err != nil {
                        return fmt.Errorf("credit paid-message recipient balance: %w", err)
                }
                if err := insertStarsTxnWithID(ctx, tx, recipientUserID, net, domain.StarsReasonPaidMessage,
                        domain.Peer{Type: domain.PeerTypeUser, ID: senderUserID}, date, transactionID); err != nil {
                        return err
                }
        }
        return nil
}

// RefundPaidMessages возвращает плательщику звёзды за ещё не возвращённые
// платные сообщения (account.toggleNoPaidMessagesException refund_charged=true,
// раунд 60). Семантика раунда 60:
//  1. исходные проводки НЕ изменяются («старые остаются без изменений»);
//     учёт уже возвращённого ведут только НОВЫЕ возвратные проводки
//     (refunded=true), поэтому повторный вызов возвращает только остаток;
//  2. сумма возврата ограничена нетто-остатком платежей и текущим балансом
//     получателя и кратна целым сообщениям (целым проводкам платежа):
//     при 800 потраченных (по 100 за сообщение) и балансе получателя 620
//     сервер вернёт 600 — как в клиентском диалоге «Вернуть N звёзд»;
//  3. создаются новые парные проводки: дебет получателя и кредит плательщика,
//     обе с флагом refunded=true (starsTransaction.refund).
func (s *StarsStore) RefundPaidMessages(ctx context.Context, ownerUserID, payerUserID int64, date int) (domain.PaidMessagesRefund, error) {
        if ownerUserID == 0 || payerUserID == 0 || ownerUserID == payerUserID {
                return domain.PaidMessagesRefund{}, domain.ErrStarsInvalidAmount
        }
        var out domain.PaidMessagesRefund
        err := withTx(ctx, s.db, "refund paid messages", func(tx pgx.Tx) error {
                first, second := ownerUserID, payerUserID
                if second < first {
                        first, second = second, first
                }
                for _, uid := range []int64{first, second} {
                        if _, err := tx.Exec(ctx, `SELECT 1 FROM stars_balances WHERE user_id = $1 FOR UPDATE`, uid); err != nil {
                                return fmt.Errorf("lock paid-message refund balances: %w", err)
                        }
                }
                refund, charges, err := refundablePaidMessagesLocked(ctx, tx, ownerUserID, payerUserID)
                if err != nil {
                        return err
                }
                if refund <= 0 {
                        out = domain.PaidMessagesRefund{}
                        return nil
                }
                // Дебет получателя (refunded=true) — возврат уходит из его баланса.
                if _, err := tx.Exec(ctx, `
UPDATE stars_balances SET balance = balance - $2, updated_at = now()
WHERE user_id = $1`, ownerUserID, refund); err != nil {
                        return fmt.Errorf("debit paid-message refund from owner: %w", err)
                }
                if _, err := insertStarsTxnFull(ctx, tx, ownerUserID, -refund, domain.StarsReasonPaidMessage,
                        domain.Peer{Type: domain.PeerTypeUser, ID: payerUserID}, date, "", "",
                        domain.StarsLedgerFlags{Refunded: true}); err != nil {
                        return err
                }
                // Кредит плательщика (refunded=true) — новые деньги на балансе.
                if _, err := tx.Exec(ctx, `
INSERT INTO stars_balances (user_id, balance, updated_at)
VALUES ($1, $2, now())
ON CONFLICT (user_id) DO UPDATE
SET balance = stars_balances.balance + EXCLUDED.balance, updated_at = now()`, payerUserID, refund); err != nil {
                        return fmt.Errorf("credit paid-message refund to payer: %w", err)
                }
                if _, err := insertStarsTxnFull(ctx, tx, payerUserID, refund, domain.StarsReasonPaidMessage,
                        domain.Peer{Type: domain.PeerTypeUser, ID: ownerUserID}, date, "", "",
                        domain.StarsLedgerFlags{Refunded: true}); err != nil {
                        return err
                }
                out = domain.PaidMessagesRefund{Refunded: refund, ClawedBack: refund, Charges: charges}
                return nil
        })
        if err != nil {
                return domain.PaidMessagesRefund{}, err
        }
        return out, nil
}

// refundablePaidMessagesLocked — сумма, доступная к возврату: нетто-остаток
// платежей payer'а (минус уже сделанные возвратные проводки), не больше
// текущего баланса получателя и кратный целым проводкам платежа (целым
// сообщениям). Возвраты потребляют префикс проводок (старые первыми), поэтому
// уже возвращённые записи пропускаются по сумме prior. Вызывается внутри
// транзакции с заблокированными балансами (или в read-only расчёте выручки).
func refundablePaidMessagesLocked(ctx context.Context, q sqlcgen.DBTX, ownerUserID, payerUserID int64) (int64, int, error) {
        // Целые проводки платежа (каждая = одно оплаченное сообщение).
        rows, err := q.Query(ctx, `
SELECT amount FROM stars_transactions
WHERE user_id = $1 AND reason = $2 AND amount < 0
  AND peer_type = $3 AND peer_id = $4
ORDER BY id ASC`, payerUserID, string(domain.StarsReasonPaidMessage), string(domain.PeerTypeUser), ownerUserID)
        if err != nil {
                return 0, 0, fmt.Errorf("load paid-message charges: %w", err)
        }
        entries := make([]int64, 0, 8)
        var gross int64
        for rows.Next() {
                var amount int64
                if err := rows.Scan(&amount); err != nil {
                        rows.Close()
                        return 0, 0, err
                }
                entries = append(entries, -amount)
                gross -= amount
        }
        rows.Close()
        if err := rows.Err(); err != nil {
                return 0, 0, fmt.Errorf("scan paid-message charges: %w", err)
        }
        if gross <= 0 {
                return 0, 0, nil
        }
        // Уже возвращённое — только НОВЫЕ возвратные проводки (refunded=true).
        var prior int64
        if err := q.QueryRow(ctx, `
SELECT COALESCE(SUM(amount), 0) FROM stars_transactions
WHERE user_id = $1 AND reason = $2 AND amount > 0 AND refunded
  AND peer_type = $3 AND peer_id = $4`, payerUserID, string(domain.StarsReasonPaidMessage),
                string(domain.PeerTypeUser), ownerUserID).Scan(&prior); err != nil {
                return 0, 0, fmt.Errorf("sum prior paid-message refunds: %w", err)
        }
        unrefunded := gross - prior
        if unrefunded <= 0 {
                return 0, 0, nil
        }
        // Баланс получателя ограничивает возврат (CHECK balance >= 0 не даёт
        // уйти в минус, поэтому ограничиваем сумму заранее).
        var balance int64
        err = q.QueryRow(ctx, `SELECT balance FROM stars_balances WHERE user_id = $1 FOR UPDATE`, ownerUserID).Scan(&balance)
        if err != nil {
                if !errors.Is(err, pgx.ErrNoRows) {
                        return 0, 0, fmt.Errorf("read paid-message owner balance: %w", err)
                }
                return 0, 0, nil
        }
        cap := unrefunded
        if balance < cap {
                cap = balance
        }
        if cap <= 0 {
                return 0, 0, nil
        }
        // Набор целых сообщений строго ниже потолка: «Вернуть N звёзд» всегда
        // кратен целым сообщениям. Порядок — СТАРЫЕ первыми (id ASC): возвраты
        // всегда потребляют префикс проводок, поэтому уже возвращённые записи
        // пропускаются по сумме prior (старые строки не изменяются, но их
        // нельзя вернуть дважды), а остаток — суффикс списка.
        var refund int64
        count := 0
        consumed := int64(0)
        for _, entry := range entries {
                if consumed < prior {
                        consumed += entry
                        continue
                }
                if refund+entry > cap {
                        break
                }
                refund += entry
                count++
        }
        return refund, count, nil
}

// RefundablePaidMessagesRevenue возвращает сумму, доступную к возврату
// получателем (account.getPaidMessagesRevenue, раунд 60): клиент показывает
// её в диалоге «Вернуть N звёзд». Только чтение, без записи и блокировок.
func (s *StarsStore) RefundablePaidMessagesRevenue(ctx context.Context, ownerUserID, payerUserID int64) (int64, error) {
        if ownerUserID == 0 || payerUserID == 0 || ownerUserID == payerUserID {
                return 0, nil
        }
        refund, _, err := refundablePaidMessagesLocked(ctx, s.db, ownerUserID, payerUserID)
        return refund, err
}

// PaidMessagesRevenue возвращает сумму непогашенных (не refund'нутых) платежей
// payer'а за сообщения в адрес peer'а: для приватных платных сообщений peer —
// сам получатель (user), для monoforum — канал-родитель (charge писал peer=channel).
func (s *StarsStore) PaidMessagesRevenue(ctx context.Context, payerUserID int64, peer domain.Peer) (int64, error) {
        if payerUserID == 0 || peer.ID == 0 || (peer.Type != domain.PeerTypeUser && peer.Type != domain.PeerTypeChannel) {
                return 0, nil
        }
        var total int64
        if err := s.db.QueryRow(ctx, `
SELECT COALESCE(SUM(-amount), 0) FROM stars_transactions
WHERE user_id = $1 AND reason = $2 AND amount < 0
  AND peer_type = $3 AND peer_id = $4 AND NOT refunded`,
                payerUserID, string(domain.StarsReasonPaidMessage), string(peer.Type), peer.ID).Scan(&total); err != nil {
                return 0, fmt.Errorf("paid messages revenue: %w", err)
        }
        return total, nil
}
