package postgres

import (
        "context"
        "testing"
        "time"

        "telesrv/internal/domain"
)

// Интеграционный тест приватных платных сообщений: атомарное списание в
// транзакции отправки (chargePaidMessageStarsTx), выручка и возврат через
// RefundPaidMessages. Требует TELESRV_TEST_POSTGRES_DSN.
func TestPaidMessagesChargeAndRefundPostgres(t *testing.T) {
        pool := testPool(t)
        ctx := context.Background()
        suffix := randomSuffix(t)
        now := int(time.Now().Unix())
        users := NewUserStore(pool)
        payer := createTestUser(t, ctx, users, "+1990"+suffix+"01", "FeePayer", "")
        owner := createTestUser(t, ctx, users, "+1990"+suffix+"02", "FeeOwner", "")

        stars := NewStarsStore(pool)
        messages := NewMessageStore(pool)

        // Стартовые балансы: грант плательщику 1000, получатель 0 (нет гранта —
        // кредитуется только выручкой).
        if _, _, err := stars.EnsureGrant(ctx, payer.ID, 1000, now); err != nil {
                t.Fatalf("grant payer: %v", err)
        }

        // Отправка платного сообщения (ставка 10): списание атомарно с сообщением.
        res, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:     payer.ID,
                RecipientUserID:  owner.ID,
                RandomID:         77101,
                Message:          "paid hello",
                Date:             now,
                PaidMessageStars: 10,
        })
        if err != nil {
                t.Fatalf("paid send: %v", err)
        }
        if res.Duplicate || res.SenderMessage.ID == 0 {
                t.Fatalf("paid send result = %+v", res)
        }
        payerBal, err := stars.GetBalance(ctx, payer.ID)
        if err != nil || payerBal.Balance != 990 {
                t.Fatalf("payer balance = %d err %v, want 990", payerBal.Balance, err)
        }
        ownerBal, err := stars.GetBalance(ctx, owner.ID)
        if err != nil || ownerBal.Balance != 10*850/1000 {
                t.Fatalf("owner balance = %d err %v, want 8 (850 permille)", ownerBal.Balance, err)
        }

        // Недостаток средств: опустошаем плательщика и ждём ErrStarsInsufficient.
        if _, err := stars.Debit(ctx, payer.ID, 990, domain.StarsReasonAdjust, domain.Peer{}, now, "", ""); err != nil {
                t.Fatalf("drain payer: %v", err)
        }
        if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:     payer.ID,
                RecipientUserID:  owner.ID,
                RandomID:         77102,
                Message:          "unpaid",
                Date:             now + 1,
                PaidMessageStars: 10,
        }); err != domain.ErrStarsInsufficient {
                t.Fatalf("insufficient send err = %v, want ErrStarsInsufficient", err)
        }
        // Сообщение не должно было создаться (откат транзакции).
        if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:     payer.ID,
                RecipientUserID:  owner.ID,
                RandomID:         77102,
                Message:          "retry",
                Date:             now + 2,
        }); err != nil {
                t.Fatalf("retry send after failed charge: %v", err)
        }

        // Выручка: брутто потраченное — 10.
        revenue, err := stars.PaidMessagesRevenue(ctx, payer.ID, domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID})
        if err != nil || revenue != 10 {
                t.Fatalf("paid messages revenue = %d err %v, want 10", revenue, err)
        }

        // Повторная отправка того же random_id (replay) не списывает повторно.
        if _, err := stars.Credit(ctx, payer.ID, 1000, domain.StarsReasonAdjust, domain.Peer{}, now, "", ""); err != nil {
                t.Fatalf("refill payer: %v", err)
        }
        before := mustBalance(t, stars, payer.ID)
        replay, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:     payer.ID,
                RecipientUserID:  owner.ID,
                RandomID:         77101,
                Message:          "paid hello",
                Date:             now,
                PaidMessageStars: 10,
        })
        if err != nil || !replay.Duplicate {
                t.Fatalf("replay send = %+v err %v, want duplicate", replay, err)
        }
        if after := mustBalance(t, stars, payer.ID); after != before {
                t.Fatalf("replay charged again: before=%d after=%d", before, after)
        }

        // ---- Раунд 60: семантика возврата ----
        // Возврат ограничен балансом получателя и кратен целым сообщениям
        // (целым проводкам платежа): брутто 10, баланс получателя 8 (< цены
        // сообщения) — вернуть нечего, диалог клиента покажет пустой возврат.
        refundable, err := stars.RefundablePaidMessagesRevenue(ctx, owner.ID, payer.ID)
        if err != nil || refundable != 0 {
                t.Fatalf("refundable revenue = %d err %v, want 0 (balance 8 < price 10)", refundable, err)
        }
        if refund, err := stars.RefundPaidMessages(ctx, owner.ID, payer.ID, now+3); err != nil || refund.Refunded != 0 {
                t.Fatalf("refund with balance below one message = %+v err %v, want empty", refund, err)
        }

        // Пример из постановки раунда 60 (в масштабе): потрачено 510 (одно
        // сообщение по 10 и пять по 100), на балансе получателя 350 —
        // доступно к возврату 310 (три целых сообщения по 100 и одно по 10,
        // каждая проводка = одно целое сообщение). Старые проводки при
        // возврате не изменяются: создаются новые парные записи
        // (refunded=true) у обеих сторон.
        for i := 0; i < 5; i++ {
                if _, err := stars.Credit(ctx, payer.ID, 100, domain.StarsReasonAdjust, domain.Peer{}, now+9+i, "", ""); err != nil {
                        t.Fatalf("top up payer round %d: %v", i, err)
                }
                if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                        SenderUserID:     payer.ID,
                        RecipientUserID:  owner.ID,
                        RandomID:         77200 + int64(i),
                        Message:          "paid hello bulk",
                        Date:             now + 10 + i,
                        PaidMessageStars: 100,
                }); err != nil {
                        t.Fatalf("bulk paid send %d: %v", i, err)
                }
        }
        // Нетто-выручка получателя за 5 сообщений по 100 при 850‰: 5*85=425,
        // плюс прежние 8 → 433. Баланс для примера ограничиваем до 350.
        if got := mustBalance(t, stars, owner.ID); got != 433 {
                t.Fatalf("owner balance after bulk sends = %d, want 433", got)
        }
        if _, err := stars.Debit(ctx, owner.ID, 83, domain.StarsReasonAdjust, domain.Peer{}, now+20, "", ""); err != nil {
                t.Fatalf("cap owner balance to 350: %v", err)
        }
        refundable, err = stars.RefundablePaidMessagesRevenue(ctx, owner.ID, payer.ID)
        if err != nil || refundable != 310 {
                t.Fatalf("refundable revenue = %d err %v, want 310 (balance 350: 3x100 + 1x10)", refundable, err)
        }
        if revenue, err := stars.PaidMessagesRevenue(ctx, payer.ID, domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}); err != nil || revenue != 510 {
                t.Fatalf("gross revenue = %d err %v, want 510", revenue, err)
        }
        refund, err := stars.RefundPaidMessages(ctx, owner.ID, payer.ID, now+21)
        if err != nil {
                t.Fatalf("refund paid messages: %v", err)
        }
        if refund.Refunded != 310 || refund.ClawedBack != 310 || refund.Charges != 4 {
                t.Fatalf("refund = %+v, want refunded 310 clawed 310 charges 4", refund)
        }
        // Плательщик получил ровно сумму возврата (первая попытка возврата
        // выше была пустой — баланс получателя не покрывал даже одно
        // сообщение, поэтому надбавка только +310).
        if got := mustBalance(t, stars, payer.ID); got != before+310 {
                t.Fatalf("payer balance after refund = %d, want %d", got, before+310)
        }
        // Получатель: 350 - 310 = 40. Старые проводки не изменяются: нетто-
        // остаток выручки (PaidMessagesRevenue) по-прежнему 200, но ДОСТУПНО
        // к возврату 0 — баланса 40 не хватает даже на одно целое сообщение
        // (100). Диалог клиента честно показывает пустой возврат.
        if got := mustBalance(t, stars, owner.ID); got != 40 {
                t.Fatalf("owner balance after refund = %d, want 40", got)
        }
        if revenue, err := stars.PaidMessagesRevenue(ctx, payer.ID, domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}); err != nil || revenue != 510 {
                t.Fatalf("gross revenue after refund = %d err %v, want 510 (old rows unchanged)", revenue, err)
        }
        if refundable, err := stars.RefundablePaidMessagesRevenue(ctx, owner.ID, payer.ID); err != nil || refundable != 0 {
                t.Fatalf("refundable after refund = %d err %v, want 0 (balance 40 < whole message)", refundable, err)
        }
        // Достаточный баланс снова открывает возврат остатка: 2 целых
        // сообщения по 100.
        if _, err := stars.Credit(ctx, owner.ID, 160, domain.StarsReasonAdjust, domain.Peer{}, now+30, "", ""); err != nil {
                t.Fatalf("top up owner balance: %v", err)
        }
        if refundable, err := stars.RefundablePaidMessagesRevenue(ctx, owner.ID, payer.ID); err != nil || refundable != 200 {
                t.Fatalf("refundable after top up = %d err %v, want 200", refundable, err)
        }
        // Старые проводки (плата и выручка) не помечены refunded — «старые
        // остаются без изменений»; помечены только НОВЫЕ возвратные строки.
        var markedOld int
        if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM stars_transactions
WHERE user_id = $1 AND reason = $2 AND refunded AND amount < 0
  AND peer_id = $3`, payer.ID, string(domain.StarsReasonPaidMessage), owner.ID).Scan(&markedOld); err != nil {
                t.Fatalf("count old refunded charges: %v", err)
        }
        if markedOld != 0 {
                t.Fatalf("old charge rows were modified: %d marked refunded", markedOld)
        }
        var newRefundRows int
        if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM stars_transactions
WHERE user_id = $1 AND reason = $2 AND refunded AND amount > 0
  AND peer_id = $3`, payer.ID, string(domain.StarsReasonPaidMessage), owner.ID).Scan(&newRefundRows); err != nil {
                t.Fatalf("count new refund credits: %v", err)
        }
        if newRefundRows != 1 {
                t.Fatalf("payer refund credit rows = %d, want 1", newRefundRows)
        }
        // Повторный возврат возвращает только остаток — 2 целых сообщения.
        again, err := stars.RefundPaidMessages(ctx, owner.ID, payer.ID, now+31)
        if err != nil || again.Refunded != 200 || again.Charges != 2 {
                t.Fatalf("second refund = %+v err %v, want refunded 200 charges 2", again, err)
        }
        if got := mustBalance(t, stars, payer.ID); got != before+310+200 {
                t.Fatalf("payer balance after second refund = %d, want %d", got, before+310+200)
        }
        if got := mustBalance(t, stars, owner.ID); got != 200-200 {
                t.Fatalf("owner balance after second refund = %d, want 0", got)
        }
        if refundable, err := stars.RefundablePaidMessagesRevenue(ctx, owner.ID, payer.ID); err != nil || refundable != 0 {
                t.Fatalf("refundable after second refund = %d err %v, want 0", refundable, err)
        }
}

func mustBalance(t *testing.T, stars *StarsStore, userID int64) int64 {
        t.Helper()
        bal, err := stars.GetBalance(context.Background(), userID)
        if err != nil {
                t.Fatalf("balance %d: %v", userID, err)
        }
        return bal.Balance
}
