package postgres

// Раунд 56: розыгрыши Premium-подписок и завершение розыгрышей.
//
// purchaseStarsPremiumGiveaway — запуск розыгрыша Premium (фиатная или
// звёздная оплата inputInvoicePremiumGiftCode с purpose
// inputStorePaymentPremiumGiveaway): публикуется карточка запуска в канале
// (messageMediaGiveaway с months), создаётся запись premium_giveaways.
//
// CompleteDueStarsGiveaways / CompleteDuePremiumGiveaways — розыгрыш
// победителей после until_date (вызывает воркер):
//   - кампания атомарно захватывается (state='active' → 'completed'),
//     поэтому воркер никогда не разыгрывает её дважды;
//   - победители выбираются из активных участников (учитываются
//     only_new_subscribers, дополнительные каналы и страны);
//   - звёзды начисляются победителям транзакцией giveaway_prize
//     (starsTransaction.giveaway_post_id) и сервисным сообщением
//     messageActionPrizeStars;
//   - невостребованные звёзды возвращаются организатору (refund);
//   - победители розыгрыша Premium получают гифткоды (gift_codes) и сервисное
//     сообщение messageActionGiftCode(via_giveaway); невостребованные призы —
//     гифткоды владельцу канала (messageActionGiftCode.unclaimed);
//   - в канал публикуются итоги messageActionGiveawayResults.

import (
        "context"
        "crypto/rand"
        "encoding/json"
        "errors"
        "fmt"
        "math/big"

        "github.com/jackc/pgx/v5"

        "telesrv/internal/domain"
        "telesrv/internal/store/postgres/sqlcgen"
)

// purchaseStarsPremiumGiveaway — запуск розыгрыша Premium-подписок.
// XTR-вариант (Currency == "XTR") списывает звёзды покупателя транзакцией
// giveaway; фиатный вариант списания не имеет.
func (s *StarsPurchaseStore) purchaseStarsPremiumGiveaway(ctx context.Context, req domain.StarsPurchaseRequest, fingerprint [32]byte) (domain.StarsPurchaseResult, error) {
        if s.channels == nil || req.Giveaway == nil {
                return domain.StarsPurchaseResult{}, domain.ErrStarsPurchaseFormInvalid
        }
        purposeJSON, err := starsPurchasePurposeJSON(req.StarsPurchaseForm)
        if err != nil {
                return domain.StarsPurchaseResult{}, domain.ErrStarsPurchaseFormInvalid
        }
        giveaway := *req.Giveaway
        transactionID := fmt.Sprintf("premium-giveaway:%d:%d", req.BuyerUserID, req.FormID)
        result := domain.StarsPurchaseResult{TransactionID: transactionID}
        // Раунд 67: официальный порядок публикаций — сначала
        // messageActionGiveawayLaunch, затем карточка messageMediaGiveaway.
        // Best-effort: ошибка пуша не отменяет оплату и публикацию карточки.
        _ = s.sendGiveawayLaunchMessage(ctx, req.BuyerUserID, giveaway.BoostPeer.ID, 0, req.Date)
        sendReq := domain.SendChannelMessageRequest{
                UserID: req.BuyerUserID, ChannelID: giveaway.BoostPeer.ID,
                RandomID: giveaway.RandomID, Date: req.Date,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGiveaway, Giveaway: &domain.MessageGiveaway{
                        OnlyNewSubscribers: giveaway.OnlyNewSubscribers, WinnersAreVisible: giveaway.WinnersAreVisible,
                        Channels: starsGiveawayChannelIDs(giveaway), CountriesISO2: append([]string(nil), giveaway.CountriesISO2...),
                        PrizeDescription: giveaway.PrizeDescription, Quantity: giveaway.Users,
                        Months: giveaway.Months, Stars: 0, UntilDate: giveaway.UntilDate,
                }},
                IdempotencyFingerprint: fingerprint[:],
        }
        debitStars := req.Currency == domain.PremiumCurrencyStars
        hooks := channelSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, _ *domain.SendChannelMessageRequest) error {
                        if err := validateStarsPurchaseForm(ctx, tx, req, true); err != nil {
                                return err
                        }
                        if found, err := starsPurchaseCommandExists(ctx, tx, req.BuyerUserID, req.FormID); err != nil {
                                return err
                        } else if found {
                                return errStarsPurchaseReplay
                        }
                        if debitStars {
                                // XTR-оплата розыгрыша: атомарное списание звёзд покупателя
                                // (баланс никогда не уходит в минус).
                                var balance int64
                                if err := tx.QueryRow(ctx, `
UPDATE stars_balances SET balance=balance-$2, updated_at=now()
WHERE user_id=$1 AND balance >= $2
RETURNING balance`, req.BuyerUserID, req.Stars).Scan(&balance); err != nil {
                                        if errors.Is(err, pgx.ErrNoRows) {
                                                _, _ = tx.Exec(ctx, `
INSERT INTO stars_balances (user_id,balance,granted,updated_at)
VALUES ($1,0,true,now()) ON CONFLICT (user_id) DO NOTHING`, req.BuyerUserID)
                                                return domain.ErrStarsInsufficient
                                        }
                                        return fmt.Errorf("debit premium giveaway stars: %w", err)
                                }
                                if _, txnErr := insertStarsTxnFull(ctx, tx, req.BuyerUserID, -req.Stars,
                                        domain.StarsReasonGiveaway, giveaway.BoostPeer, req.Date, "", "",
                                        domain.StarsLedgerFlags{}); txnErr != nil {
                                        return err
                                }
                                result.Balance = domain.StarsBalance{UserID: req.BuyerUserID, Balance: balance}
                        }
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendChannelMessageResult) error {
                        if sent.Message.ID <= 0 || sent.Event.Pts <= 0 || sent.Event.PtsCount != 1 {
                                return fmt.Errorf("settle premium giveaway: invalid channel send receipt")
                        }
                        countriesJSON, _ := json.Marshal(giveaway.CountriesISO2)
                        // Раунд 59: created_at — timestamptz (0208), unix-секунды
                        // серверного времени конвертируются to_timestamp; до этого
                        // settlement падал на encode args[13] (SQLSTATE XX000).
                        if _, err := tx.Exec(ctx, `
INSERT INTO premium_giveaways
        (buyer_user_id,form_id,channel_id,launch_message_id,random_id,months,users,until_date,
         only_new_subscribers,winners_are_visible,prize_description,countries_json,purpose_json,state,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'active',to_timestamp($14))`,
                                req.BuyerUserID, req.FormID, giveaway.BoostPeer.ID, sent.Message.ID, giveaway.RandomID,
                                giveaway.Months, giveaway.Users, giveaway.UntilDate,
                                giveaway.OnlyNewSubscribers, giveaway.WinnersAreVisible, giveaway.PrizeDescription,
                                countriesJSON, purposeJSON, req.Date); err != nil {
                                return fmt.Errorf("insert premium giveaway campaign: %w", err)
                        }
                        if _, err := tx.Exec(ctx, `
INSERT INTO stars_purchase_commands
        (buyer_user_id,form_id,kind,request_fingerprint,recipient_user_id,spend_peer_type,spend_peer_id,purpose_json,stars,currency,amount,
         balance_after,transaction_id,created_at)
VALUES($1,$2,$3,$4,NULL,NULL,NULL,$5,$6,$7,$8,$9,$10,$11)`,
                                req.BuyerUserID, req.FormID, string(req.Kind), fingerprint[:], purposeJSON,
                                req.Stars, req.Currency, req.Amount, result.Balance.Balance, transactionID, req.Date); err != nil {
                                return fmt.Errorf("insert premium giveaway purchase command: %w", err)
                        }
                        result.ChannelSend = sent
                        return nil
                },
        }
        sent, err := s.channels.sendChannelMessageWithHooks(ctx, sendReq, hooks)
        if err != nil {
                if errors.Is(err, errStarsPurchaseReplay) {
                        if replay, found, replayErr := s.loadStarsPurchaseReplay(ctx, req, fingerprint); replayErr != nil || found {
                                return replay, replayErr
                        }
                }
                return domain.StarsPurchaseResult{}, err
        }
        if sent.Duplicate {
                if replay, found, replayErr := s.loadStarsPurchaseReplay(ctx, req, fingerprint); replayErr != nil || found {
                        return replay, replayErr
                }
                return domain.StarsPurchaseResult{}, domain.ErrStarsPurchaseFormInvalid
        }
        result.ChannelSend = sent
        return result, nil
}

// ---- розыгрыш победителей ----

// premiumGiveawayRow — снимок активного розыгрыша Premium.
type premiumGiveawayRow struct {
        ID                 int64
        BuyerUserID        int64
        ChannelID          int64
        LaunchMessageID    int
        Months             int
        Users              int
        CreatedAt          int
        UntilDate          int
        OnlyNewSubscribers bool
        WinnersAreVisible  bool
        PrizeDescription   string
        CountriesISO2      []string
        AdditionalPeers    []domain.Peer
}

// CompleteDueStarsGiveaways завершает все активные розыгрыши звёзд с истёкшим
// дедлайном и возвращает число разыгранных кампаний.
func (s *StarsPurchaseStore) CompleteDueStarsGiveaways(ctx context.Context, now, limit int) (int, error) {
        if s == nil || s.db == nil || now <= 0 {
                return 0, domain.ErrStarsPurchaseFormInvalid
        }
        rows, err := s.db.Query(ctx, `
SELECT id, buyer_user_id, channel_id, launch_message_id, stars, users, per_user_stars,
COALESCE(created_at, 0), until_date, purpose_json
FROM stars_giveaways WHERE state='active' AND until_date <= $1 ORDER BY until_date, id LIMIT $2`, now, clampDrawLimit(limit))
        if err != nil {
                return 0, fmt.Errorf("scan due stars giveaways: %w", err)
        }
        type due struct {
                id, buyer, channel, stars, perUser int64
                launch                             int
                users, createdAt, untilDate        int
                purpose                            domain.StarsGiveawayPurchase
        }
        var pending []due
        for rows.Next() {
                var d due
                var launch, createdAt, until int64
                var purposeJSON []byte
                if err := rows.Scan(&d.id, &d.buyer, &d.channel, &launch, &d.stars, &d.users, &d.perUser, &createdAt, &until, &purposeJSON); err != nil {
                        rows.Close()
                        return 0, fmt.Errorf("scan stars giveaway: %w", err)
                }
                // Раунд 67: until_date берётся из колонки — предоплаченные кампании
                // старых версий не сохраняли её в purpose_json (в итогах была
                // нулевая дата и клиент не рисовал список победителей).
                d.launch, d.createdAt, d.untilDate = int(launch), int(createdAt), int(until)
                _ = json.Unmarshal(purposeJSON, &d.purpose)
                pending = append(pending, d)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
                return 0, err
        }
        completed := 0
        var failures []error
        for _, d := range pending {
                ok, drawErr := s.completeStarsGiveaway(ctx, d.id, d.buyer, d.channel, d.stars, d.perUser, d.launch, d.users, d.createdAt, d.untilDate, d.purpose, now)
                if drawErr != nil {
                        // Разовая кампания не должна блокировать остальные, но ошибка
                        // больше не глотается молча: воркер и lazy-путь видят причину.
                        failures = append(failures, fmt.Errorf("stars giveaway %d: %w", d.id, drawErr))
                        continue
                }
                if ok {
                        completed++
                }
        }
        return completed, errors.Join(failures...)
}

// CompleteDuePremiumGiveaways завершает активные розыгрыши Premium с истёкшим
// дедлайном и возвращает число разыгранных кампаний.
func (s *StarsPurchaseStore) CompleteDuePremiumGiveaways(ctx context.Context, now, limit int) (int, error) {
        if s == nil || s.db == nil || now <= 0 {
                return 0, domain.ErrStarsPurchaseFormInvalid
        }
        rows, err := s.db.Query(ctx, `
SELECT id, buyer_user_id, channel_id, launch_message_id, months, users,
COALESCE(EXTRACT(epoch FROM created_at)::bigint, 0), until_date,
only_new_subscribers, winners_are_visible, prize_description, countries_json, purpose_json
FROM premium_giveaways WHERE state='active' AND until_date <= $1 ORDER BY until_date, id LIMIT $2`, now, clampDrawLimit(limit))
        if err != nil {
                return 0, fmt.Errorf("scan due premium giveaways: %w", err)
        }
        var pending []premiumGiveawayRow
        for rows.Next() {
                var g premiumGiveawayRow
                var launch, createdAt, until int64
                var countries, purposeJSON []byte
                if err := rows.Scan(&g.ID, &g.BuyerUserID, &g.ChannelID, &launch, &g.Months, &g.Users,
                        &createdAt, &until, &g.OnlyNewSubscribers, &g.WinnersAreVisible, &g.PrizeDescription, &countries, &purposeJSON); err != nil {
                        rows.Close()
                        return 0, fmt.Errorf("scan premium giveaway: %w", err)
                }
                g.LaunchMessageID, g.CreatedAt, g.UntilDate = int(launch), int(createdAt), int(until)
                if len(countries) > 0 {
                        _ = json.Unmarshal(countries, &g.CountriesISO2)
                }
                // Раунд 62: дополнительные каналы/группы из purpose — обязательная
                // подписка для участия и исключение их админов/владельца.
                if len(purposeJSON) > 0 {
                        var purpose domain.StarsGiveawayPurchase
                        if json.Unmarshal(purposeJSON, &purpose) == nil {
                                g.AdditionalPeers = purpose.AdditionalPeers
                        }
                }
                pending = append(pending, g)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
                return 0, err
        }
        completed := 0
        var failures []error
        for _, g := range pending {
                ok, drawErr := s.completePremiumGiveaway(ctx, g, now)
                if drawErr != nil {
                        failures = append(failures, fmt.Errorf("premium giveaway %d: %w", g.ID, drawErr))
                        continue
                }
                if ok {
                        completed++
                }
        }
        return completed, errors.Join(failures...)
}

func clampDrawLimit(limit int) int {
        if limit <= 0 || limit > 100 {
                return 20
        }
        return limit
}

// winnerCandidate — участник, прошедший все фильтры кампании.
type winnerCandidate struct {
        UserID  int64
        Country string
}

// eligibleGiveawayMembers выбирает участников розыгрыша: активные участники
// канала (не админы, не удалённые, не боты — раунд 65: u.is_bot = false,
// боты не могут участвовать в розыгрышах), при only_new_subscribers —
// присоединившиеся после старта кампании, при countries — совпадающая страна.
// Дополнительные каналы обязательны к вступлению (requireChannelJoin).
func (s *StarsPurchaseStore) eligibleGiveawayMembers(ctx context.Context, db sqlcgen.DBTX, channelIDs []int64, startDate int, onlyNew bool, countries []string, requireChannelJoin bool) ([]winnerCandidate, error) {
        rows, err := db.Query(ctx, `
SELECT cm.user_id, COALESCE((SELECT cc.iso2 FROM country_codes cc WHERE cc.country_code=u.country_code ORDER BY cc.id LIMIT 1),'')
FROM channel_members cm
JOIN users u ON u.id = cm.user_id
WHERE cm.channel_id = $1 AND cm.status = $2 AND cm.role = $3 AND u.deleted_at IS NULL
  AND u.is_bot = false
  -- Раунд 70: замороженные аккаунты не участвуют в розыгрышах (как и
  -- удалённые — они отсекаются u.deleted_at IS NULL), даже если до
  -- ограничений состояли в канале/группе.
  AND NOT EXISTS (
    SELECT 1 FROM account_restrictions ar WHERE ar.user_id = u.id AND ar.frozen
  )`,
                channelIDs[0], string(domain.ChannelMemberActive), string(domain.ChannelRoleMember))
        if err != nil {
                return nil, fmt.Errorf("load giveaway candidates: %w", err)
        }
        candidates := make([]winnerCandidate, 0, 64)
        for rows.Next() {
                var c winnerCandidate
                if err := rows.Scan(&c.UserID, &c.Country); err != nil {
                        rows.Close()
                        return nil, err
                }
                candidates = append(candidates, c)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
                return nil, err
        }
        // Дополнительные каналы: участник должен состоять во всех обязательных;
        // админы и владелец добавленных каналов и групп не могут участвовать
        // (раунд 62).
        if requireChannelJoin && len(channelIDs) > 1 {
                filtered := candidates[:0]
                for _, c := range candidates {
                        ok := true
                        for _, channelID := range channelIDs[1:] {
                                var role, status string
                                err := db.QueryRow(ctx, `SELECT role,status FROM channel_members WHERE channel_id=$1 AND user_id=$2`, channelID, c.UserID).Scan(&role, &status)
                                if err != nil || status != string(domain.ChannelMemberActive) {
                                        ok = false
                                        break
                                }
                                if role == string(domain.ChannelRoleCreator) || role == string(domain.ChannelRoleAdmin) {
                                        // Админы и владелец добавленных каналов/групп не участвуют.
                                        ok = false
                                        break
                                }
                        }
                        if ok {
                                filtered = append(filtered, c)
                        }
                }
                candidates = filtered
        }
        // only_new_subscribers: joined_at канала должен быть позже старта кампании.
        if onlyNew {
                filtered := candidates[:0]
                for _, c := range candidates {
                        var joinedAt int64
                        err := db.QueryRow(ctx, `SELECT COALESCE(joined_at,0) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, channelIDs[0], c.UserID).Scan(&joinedAt)
                        if err != nil || int(joinedAt) <= startDate {
                                continue
                        }
                        filtered = append(filtered, c)
                }
                candidates = filtered
        }
        if len(countries) > 0 {
                allowed := make(map[string]struct{}, len(countries))
                for _, country := range countries {
                        allowed[country] = struct{}{}
                }
                filtered := candidates[:0]
                for _, c := range candidates {
                        if _, ok := allowed[c.Country]; ok {
                                filtered = append(filtered, c)
                        }
                }
                candidates = filtered
        }
        return candidates, nil
}

// pickRandomWinners выбирает count уникальных участников (криптослучайно).
func pickRandomWinners(candidates []winnerCandidate, count int) []winnerCandidate {
        if count >= len(candidates) {
                return append([]winnerCandidate(nil), candidates...)
        }
        picked := make([]winnerCandidate, 0, count)
        chosen := make(map[int]struct{}, count)
        for len(picked) < count {
                idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(candidates))))
                if err != nil {
                        break
                }
                i := int(idx.Int64())
                if _, seen := chosen[i]; seen {
                        continue
                }
                chosen[i] = struct{}{}
                picked = append(picked, candidates[i])
        }
        return picked
}

// claimStarsGiveaway атомарно захватывает кампанию (active → completed),
// гарантируя, что розыгрыш выполнится ровно один раз.
func (s *StarsPurchaseStore) claimStarsGiveaway(ctx context.Context, giveawayID int64, now int) (bool, error) {
        tag, err := s.db.Exec(ctx, `UPDATE stars_giveaways SET state='completed'
WHERE id=$1 AND state='active' AND until_date <= $2`, giveawayID, now)
        if err != nil {
                return false, err
        }
        return tag.RowsAffected() == 1, nil
}

func (s *StarsPurchaseStore) claimPremiumGiveaway(ctx context.Context, giveawayID int64, now int) (bool, error) {
        tag, err := s.db.Exec(ctx, `UPDATE premium_giveaways SET state='completed', completed_at=to_timestamp($2)
WHERE id=$1 AND state='active' AND until_date <= $2`, giveawayID, now)
        if err != nil {
                return false, err
        }
        return tag.RowsAffected() == 1, nil
}

// completeStarsGiveaway — розыгрыш звёзд: победители получают звёзды
// (транзакция giveaway_prize + messageActionPrizeStars), невостребованные
// звёзды возвращаются организатору (refund); в канал публикуются итоги.
// Раунд 67: untilDate — дата окончания из колонки stars_giveaways (fallback —
// purpose.UntilDate для кампаний, у которых она была в purpose_json).
func (s *StarsPurchaseStore) completeStarsGiveaway(ctx context.Context, giveawayID, buyerUserID, channelID, stars, perUserStars int64, launchMessageID, users, createdAt, untilDate int, purpose domain.StarsGiveawayPurchase, now int) (bool, error) {
        if s.channels == nil || s.messages == nil {
                return false, domain.ErrStarsPurchaseFormInvalid
        }
        if untilDate <= 0 {
                untilDate = purpose.UntilDate
        }
        claimed, err := s.claimStarsGiveaway(ctx, giveawayID, now)
        if err != nil || !claimed {
                return false, err
        }
        channelPeers := []int64{channelID}
        for _, peer := range purpose.AdditionalPeers {
                if peer.ID > 0 && peer.Type == domain.PeerTypeChannel {
                        channelPeers = append(channelPeers, peer.ID)
                }
        }
        candidates, err := s.eligibleGiveawayMembers(ctx, s.db, channelPeers, createdAt,
                purpose.OnlyNewSubscribers, purpose.CountriesISO2, true)
        if err != nil {
                return true, err
        }
        winners := pickRandomWinners(candidates, users)
        channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
        // 1. Призовые звёзды победителям: транзакция giveaway_prize (детерминированный
        // публичный ID) + сервисное сообщение messageActionPrizeStars.
        for _, w := range winners {
                prizeTxnID := fmt.Sprintf("stars-giveaway-prize:%d:%d", giveawayID, w.UserID)
                var balance int64
                if err := s.db.QueryRow(ctx, `
INSERT INTO stars_balances (user_id,balance,updated_at) VALUES($1,$2,now())
ON CONFLICT (user_id) DO UPDATE SET balance=stars_balances.balance+EXCLUDED.balance, updated_at=now()
RETURNING balance`, w.UserID, perUserStars).Scan(&balance); err != nil {
                        return true, fmt.Errorf("credit giveaway prize: %w", err)
                }
                if _, err := insertStarsTxnPool(ctx, s.db, w.UserID, perUserStars, domain.StarsReasonGiveawayPrize,
                        channelPeer, now, "", "", prizeTxnID,
                        domain.StarsLedgerFlags{GiveawayMsgID: launchMessageID}); err != nil {
                        return true, err
                }
                media := &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionPrizeStars,
                        PrizeStars: &domain.MessagePrizeStarsAction{
                                Stars: perUserStars, TransactionID: prizeTxnID,
                                BoostPeer: channelPeer, GiveawayMsgID: launchMessageID,
                        },
                }}
                sendReq := domain.SendPrivateTextRequest{
                        SenderUserID: domain.OfficialSystemUserID, RecipientUserID: w.UserID,
                        RandomID: lifecycleCommandRandomID("giveaway-prize", giveawayID, w.UserID),
                        Date:     now, Media: media, OriginUserID: domain.OfficialSystemUserID,
                }
                if _, err := s.messages.sendPrivateTextWithHooks(ctx, sendReq, privateSendTxHooks{}); err != nil {
                        return true, err
                }
        }
        // 2. Возврат невостребованных звёзд владельцу главного канала
        // (раунд 62: нераспределённые призы приходят владельцу канала без
        // указания победителя).
        if unclaimed := int64(users-len(winners)) * perUserStars; unclaimed > 0 {
                ownerID, ownerErr := s.channelOwnerID(ctx, channelID)
                if ownerErr != nil {
                        ownerID = buyerUserID // запасной вариант — организатор
                }
                refundTxnID := fmt.Sprintf("stars-giveaway-refund:%d", giveawayID)
                if _, err := s.db.Exec(ctx, `
INSERT INTO stars_balances (user_id,balance,granted,updated_at) VALUES($1,$2,true,now())
ON CONFLICT (user_id) DO UPDATE SET balance=stars_balances.balance+EXCLUDED.balance, updated_at=now()`,
                        ownerID, unclaimed); err != nil {
                        return true, fmt.Errorf("refund unclaimed stars: %w", err)
                }
                if _, err := insertStarsTxnPool(ctx, s.db, ownerID, unclaimed, domain.StarsReasonGiveawayRefund,
                        channelPeer, now, "", "", refundTxnID,
                        domain.StarsLedgerFlags{Refunded: true, GiveawayMsgID: launchMessageID}); err != nil {
                        return true, err
                }
                // Квитанция владельцу: messageActionPrizeStars.unclaimed.
                media := &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionPrizeStars,
                        PrizeStars: &domain.MessagePrizeStarsAction{
                                Unclaimed: true, Stars: unclaimed, TransactionID: refundTxnID,
                                BoostPeer: channelPeer, GiveawayMsgID: launchMessageID,
                        },
                }}
                sendReq := domain.SendPrivateTextRequest{
                        SenderUserID: domain.OfficialSystemUserID, RecipientUserID: ownerID,
                        RandomID: lifecycleCommandRandomID("giveaway-refund", giveawayID),
                        Date:     now, Media: media, OriginUserID: domain.OfficialSystemUserID,
                }
                if _, err := s.messages.sendPrivateTextWithHooks(ctx, sendReq, privateSendTxHooks{}); err != nil {
                        return true, err
                }
        }
        // 3. Бусты каналу: yearly_boosts на год (раунд 62, см. документацию
        // розыгрышей — канал получает yearly_boosts бустов на один год).
        if err := s.grantGiveawayBoostSlots(ctx, channelID, launchMessageID,
                purpose.YearlyBoosts, now+365*24*60*60, now); err != nil {
                return true, err
        }
        // 4. Итоги в канале: messageMediaGiveawayResults (список победителей
        // при winners_are_visible) + сервисное messageActionGiveawayResults.
        if err := s.sendGiveawayResultsMessage(ctx, buyerUserID, channelID, launchMessageID,
                purpose.WinnersAreVisible, winners, len(winners), users-len(winners),
                0, stars, untilDate, purpose.OnlyNewSubscribers,
                len(purpose.AdditionalPeers), purpose.PrizeDescription, now); err != nil {
                return true, err
        }
        return true, nil
}

// sendGiveawayLaunchMessage — сервисное сообщение messageActionGiveawayLaunch
// о старте розыгрыша в главном канале/группе (раунд 62, см. дампы: launch
// со stars=null для Premium и stars=сумма для звёздного). Best-effort:
// ошибка не откатывает сам запуск (запуск уже совершён), но лог не ведётся
// в store — вызывающий слой пишет в свои логи при необходимости.
func (s *StarsPurchaseStore) sendGiveawayLaunchMessage(ctx context.Context, userID, channelID int64, stars int64, date int) error {
        if s.channels == nil || channelID <= 0 || userID <= 0 {
                return domain.ErrStarsPurchaseFormInvalid
        }
        _, err := s.channels.sendChannelMessageWithHooks(ctx, domain.SendChannelMessageRequest{
                UserID: userID, ChannelID: channelID, Date: date,
                RandomID: lifecycleCommandRandomID("giveaway-launch", channelID, stars, date),
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                        ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiveawayLaunch,
                                GiveawayLaunch: &domain.MessageGiveawayLaunchAction{Stars: stars}}},
        }, channelSendTxHooks{})
        return err
}

// sendGiveawayResultsMessage — итоговое сообщение розыгрыша, ровно ОДНО
// публикация (раунд 67, требования дампов официального сервера):
//   - победители видимы → сообщение с media=messageMediaGiveawayResults
//     (ответ на карточку запуска, winners — идентификаторы победителей,
//     until_date — дата окончания кампании);
//   - победители скрыты → сервисное messageActionGiveawayResults только с
//     числом победителей и нераспределённых призов.
// Раньше отправлялись оба сообщения сразу: при скрытых победителях клиент
// получал карточку с media (а сервисное сообщение терялось), при видимых —
// дубль.
func (s *StarsPurchaseStore) sendGiveawayResultsMessage(ctx context.Context, userID, channelID int64, launchMsgID int, visible bool, winners []winnerCandidate, winnersCount, unclaimedCount int, months int, stars int64, untilDate int, onlyNew bool, additionalCount int, prizeDescription string, date int) error {
        if s.channels == nil || channelID <= 0 {
                return domain.ErrStarsPurchaseFormInvalid
        }
        if visible {
                winnerIDs := make([]int64, 0, len(winners))
                for _, w := range winners {
                        winnerIDs = append(winnerIDs, w.UserID)
                }
                results := domain.MessageGiveawayResults{
                        ChannelID: channelID, LaunchMsgID: launchMsgID,
                        WinnersCount: winnersCount, UnclaimedCount: unclaimedCount,
                        UntilDate: untilDate, OnlyNewSubscribers: onlyNew,
                        AdditionalPeersCount: additionalCount, Months: months, Stars: stars,
                        PrizeDescription: prizeDescription,
                        Winners:          winnerIDs,
                }
                _, err := s.channels.sendChannelMessageWithHooks(ctx, domain.SendChannelMessageRequest{
                        UserID: userID, ChannelID: channelID,
                        RandomID: giveawayResultsRandomID(int64(launchMsgID)), Date: date,
                        ReplyTo: &domain.MessageReply{MessageID: launchMsgID, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}},
                        Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGiveawayResults, GiveawayResults: &results},
                }, channelSendTxHooks{})
                return err
        }
        _, err := s.channels.sendChannelMessageWithHooks(ctx, domain.SendChannelMessageRequest{
                UserID: userID, ChannelID: channelID,
                RandomID: lifecycleCommandRandomID("giveaway-results", channelID, launchMsgID), Date: date,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionGiveawayResults,
                        GiveawayResults: &domain.MessageGiveawayResultsAction{
                                Stars: stars > 0, WinnersCount: winnersCount, UnclaimedCount: unclaimedCount,
                        }},
        }}, channelSendTxHooks{})
        return err
}

// grantGiveawayBoostSlots — выдаёт каналу бусты от розыгрыша (раунд 62:
// «от розыгрыша канал получает указанное количество бустов»). count слотов
// канала создаются от имени системного аккаунта 777000 с флагом giveaway
// и привязкой к сообщению запуска; expires — срок действия бустов.
func (s *StarsPurchaseStore) grantGiveawayBoostSlots(ctx context.Context, channelID int64, launchMsgID int, count int, expires int, now int) error {
        if count <= 0 {
                return nil
        }
        const systemSlotBase = 100001
        for i := 0; i < count; i++ {
                slot := domain.PremiumBoostSlot{
                        UserID: domain.OfficialSystemUserID, Slot: systemSlotBase + i,
                        Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID},
                        Date: now, Expires: expires, Giveaway: true, GiveawayMsgID: launchMsgID,
                }
                if err := upsertPremiumBoostSlot(ctx, s.db, slot); err != nil {
                        return fmt.Errorf("grant giveaway boost slot %d: %w", i, err)
                }
        }
        return nil
}

func giveawayResultsRandomID(giveawayID int64) int64 {
        return -giveawayID // стабильный «случайный» id для идемпотентного повтора итогов
}

// completePremiumGiveaway — розыгрыш Premium: победители получают гифткоды
// (messageActionGiftCode.via_giveaway), невостребованные призы — гифткоды
// владельцу канала (messageActionGiftCode.unclaimed); в канал публикуются итоги.
func (s *StarsPurchaseStore) completePremiumGiveaway(ctx context.Context, g premiumGiveawayRow, now int) (bool, error) {
        if s.channels == nil || s.messages == nil || s.db == nil {
                return false, domain.ErrStarsPurchaseFormInvalid
        }
        claimed, err := s.claimPremiumGiveaway(ctx, g.ID, now)
        if err != nil || !claimed {
                return false, err
        }
        months := g.Months
        days := s.premiumPlanDurationDays(ctx, months)
        ownerID, err := s.channelOwnerID(ctx, g.ChannelID)
        if err != nil {
                return true, err
        }
        channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: g.ChannelID}
        // Раунд 62: участники — с проверкой подписки на дополнительные
        // каналы/группы; админы и владелец добавленных каналов не участвуют.
        participantChannels := []int64{g.ChannelID}
        for _, peer := range g.AdditionalPeers {
                if peer.ID > 0 && peer.Type == domain.PeerTypeChannel {
                        participantChannels = append(participantChannels, peer.ID)
                }
        }
        candidates, err := s.eligibleGiveawayMembers(ctx, s.db, participantChannels, g.CreatedAt,
                g.OnlyNewSubscribers, g.CountriesISO2, true)
        if err != nil {
                return true, err
        }
        winners := pickRandomWinners(candidates, g.Users)
        // 1. Гифткод + сервисное сообщение каждому победителю: в параметрах
        // кода — отправитель (главный канал), получатель (победитель),
        // основание (сообщение о розыгрыше) и дата начала розыгрыша
        // (CreatedAt = g.CreatedAt, раунд 62).
        for _, w := range winners {
                code := domain.GiftCode{
                        Slug: NewGiftCodeSlug(), CreatorUserID: g.BuyerUserID, ChannelID: g.ChannelID,
                        GiveawayMsgID: g.LaunchMessageID, Months: months, Days: days,
                        ViaGiveaway: true, Source: domain.GiftCodeSourceGiveaway, Status: domain.GiftCodeStatusActive,
                        CreatedAt: g.CreatedAt,
                }
                created, err := NewGiftCodesStore(s.db).CreateGiftCode(ctx, code)
                if err != nil {
                        return true, err
                }
                media := &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionGiftCode,
                        GiftCode: &domain.MessageGiftCodeAction{
                                ViaGiveaway: true, BoostPeer: channelPeer,
                                Days: domain.PremiumGiftStickerDays(months), Slug: created.Slug, Message: g.PrizeDescription,
                        },
                }}
                sendReq := domain.SendPrivateTextRequest{
                        SenderUserID: domain.OfficialSystemUserID, RecipientUserID: w.UserID,
                        RandomID: lifecycleCommandRandomID("premium-giveaway-winner", g.ID, w.UserID),
                        Date:     now, Media: media, OriginUserID: domain.OfficialSystemUserID,
                }
                if _, err := s.messages.sendPrivateTextWithHooks(ctx, sendReq, privateSendTxHooks{}); err != nil {
                        return true, err
                }
        }
        // 2. Невостребованные призы — гифткоды владельцу канала без указания
        // победителя (unclaimed), раунд 62.
        for i := len(winners); i < g.Users; i++ {
                code := domain.GiftCode{
                        Slug: NewGiftCodeSlug(), CreatorUserID: g.BuyerUserID, ChannelID: g.ChannelID,
                        GiveawayMsgID: g.LaunchMessageID, Months: months, Days: days,
                        ViaGiveaway: true, Unclaimed: true, Source: domain.GiftCodeSourceGiveaway,
                        Status: domain.GiftCodeStatusActive, CreatedAt: g.CreatedAt,
                }
                created, err := NewGiftCodesStore(s.db).CreateGiftCode(ctx, code)
                if err != nil {
                        return true, err
                }
                media := &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionGiftCode,
                        GiftCode: &domain.MessageGiftCodeAction{
                                ViaGiveaway: true, Unclaimed: true, BoostPeer: channelPeer,
                                Days: domain.PremiumGiftStickerDays(months), Slug: created.Slug, Message: g.PrizeDescription,
                        },
                }}
                sendReq := domain.SendPrivateTextRequest{
                        SenderUserID: domain.OfficialSystemUserID, RecipientUserID: ownerID,
                        RandomID: lifecycleCommandRandomID("premium-giveaway-unclaimed", g.ID, int64(i)),
                        Date:     now, Media: media, OriginUserID: domain.OfficialSystemUserID,
                }
                if _, err := s.messages.sendPrivateTextWithHooks(ctx, sendReq, privateSendTxHooks{}); err != nil {
                        return true, err
                }
        }
        // 3. Бусты каналу: giveaway_boosts_per_premium (4) буста от каждого
        // победителя на срок призовой подписки (раунд 62, документация
        // розыгрышей: канал из boost_peer получает giveaway_boosts_per_premium
        // бустов от каждого победителя).
        durationSeconds := days * 24 * 60 * 60
        if durationSeconds < 30*24*60*60 {
                durationSeconds = 30 * 24 * 60 * 60
        }
        if err := s.grantGiveawayBoostSlots(ctx, g.ChannelID, g.LaunchMessageID,
                len(winners)*domain.GiveawayBoostsPerPremium, now+durationSeconds, now); err != nil {
                return true, err
        }
        // 4. Итоги в канале: messageMediaGiveawayResults (победители — только
        // при winners_are_visible) + сервисное messageActionGiveawayResults.
        if err := s.sendGiveawayResultsMessage(ctx, ownerID, g.ChannelID, g.LaunchMessageID,
                g.WinnersAreVisible, winners, len(winners), g.Users-len(winners),
                months, 0, g.UntilDate, g.OnlyNewSubscribers,
                len(g.AdditionalPeers), g.PrizeDescription, now); err != nil {
                return true, err
        }
        return true, nil
}

// getPremiumGiveawayInfo — payments.getGiveawayInfo для розыгрышей Premium
// (раунд 62: «Подробнее» и проверка выполненных условий по нажатию на
// сообщение розыгрыша). Тот же набор правил, что и у звёздных розыгрышей:
// подписка на главный и дополнительные каналы, только новые подписчики,
// страны; админы и владелец каналов не участвуют.
func (s *StarsPurchaseStore) getPremiumGiveawayInfo(ctx context.Context, viewerUserID, channelID int64, messageID, date int) (domain.StarsGiveawayInfo, error) {
        if s == nil || s.db == nil {
                return domain.StarsGiveawayInfo{}, domain.ErrStarsPurchaseFormInvalid
        }
        var purposeJSON, countriesJSON []byte
        var state string
        var startDate, untilDate int64
        var onlyNew bool
        err := s.db.QueryRow(ctx, `
SELECT purpose_json, countries_json, state,
COALESCE(EXTRACT(epoch FROM created_at)::bigint, 0), until_date, only_new_subscribers
FROM premium_giveaways WHERE channel_id=$1 AND launch_message_id=$2`, channelID, messageID).
                Scan(&purposeJSON, &countriesJSON, &state, &startDate, &untilDate, &onlyNew)
        if errors.Is(err, pgx.ErrNoRows) {
                return domain.StarsGiveawayInfo{}, domain.ErrMessageIDInvalid
        }
        if err != nil {
                return domain.StarsGiveawayInfo{}, fmt.Errorf("load premium giveaway info: %w", err)
        }
        info := domain.StarsGiveawayInfo{StartDate: int(startDate)}
        if state == "cancelled" {
                return info, nil
        }
        if state != "active" || date >= int(untilDate) {
                info.PreparingResults = true
                return info, nil
        }
        channels := []int64{channelID}
        if len(purposeJSON) > 0 {
                var purpose domain.StarsGiveawayPurchase
                if json.Unmarshal(purposeJSON, &purpose) == nil {
                        for _, peer := range purpose.AdditionalPeers {
                                if peer.ID > 0 && peer.Type == domain.PeerTypeChannel {
                                        channels = append(channels, peer.ID)
                                }
                        }
                }
        }
        for _, requiredChannelID := range channels {
                var role, status string
                var joinedAt int
                err := s.db.QueryRow(ctx, `
SELECT role,status,COALESCE(joined_at,0) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, requiredChannelID, viewerUserID).
                        Scan(&role, &status, &joinedAt)
                if errors.Is(err, pgx.ErrNoRows) {
                        return info, nil
                }
                if err != nil {
                        return domain.StarsGiveawayInfo{}, fmt.Errorf("load giveaway participant membership: %w", err)
                }
                if status != string(domain.ChannelMemberActive) {
                        return info, nil
                }
                if role == string(domain.ChannelRoleCreator) || role == string(domain.ChannelRoleAdmin) {
                        // Админы и владелец каналов розыгрыша не участвуют.
                        info.AdminDisallowedChatID = requiredChannelID
                        return info, nil
                }
                if onlyNew && joinedAt > 0 && joinedAt <= int(startDate) {
                        info.JoinedTooEarlyDate = joinedAt
                        return info, nil
                }
        }
        if len(countriesJSON) > 0 {
                var countries []string
                _ = json.Unmarshal(countriesJSON, &countries)
                if len(countries) > 0 {
                        var country string
                        if err := s.db.QueryRow(ctx, `
SELECT COALESCE((SELECT cc.iso2 FROM country_codes cc WHERE cc.country_code=u.country_code ORDER BY cc.id LIMIT 1),'')
FROM users u WHERE u.id=$1`, viewerUserID).Scan(&country); err != nil {
                                return domain.StarsGiveawayInfo{}, fmt.Errorf("load giveaway participant country: %w", err)
                        }
                        allowed := false
                        for _, candidate := range countries {
                                if candidate == country {
                                        allowed = true
                                        break
                                }
                        }
                        if !allowed {
                                info.DisallowedCountry = country
                                return info, nil
                        }
                }
        }
        info.Participating = true
        return info, nil
}

// channelOwnerID возвращает создателя канала (получателя невостребованных призов).
func (s *StarsPurchaseStore) channelOwnerID(ctx context.Context, channelID int64) (int64, error) {
        var ownerID int64
        err := s.db.QueryRow(ctx, `SELECT user_id FROM channel_members
WHERE channel_id=$1 AND role=$2 LIMIT 1`, channelID, string(domain.ChannelRoleCreator)).Scan(&ownerID)
        if errors.Is(err, pgx.ErrNoRows) {
                return 0, domain.ErrChannelInvalid
        }
        if err != nil {
                return 0, fmt.Errorf("load channel owner: %w", err)
        }
        return ownerID, nil
}

// insertStarsTxnPool — запись流水 вне транзакции (пул-соединение).
func insertStarsTxnPool(ctx context.Context, db sqlcgen.DBTX, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc, transactionID string, flags domain.StarsLedgerFlags) (int64, error) {
        return insertStarsTxnRow(ctx, db, userID, amount, reason, peer, date, title, desc, transactionID, flags)
}

// premiumPlanDurationDays читает длительность плана из каталога Premium;
// при отсутствии плана — приблизительные 30 дней на месяц.
func (s *StarsPurchaseStore) premiumPlanDurationDays(ctx context.Context, months int) int {
        var days int
        err := s.db.QueryRow(ctx, `SELECT duration_days FROM premium_plans WHERE months=$1 ORDER BY version DESC LIMIT 1`, months).Scan(&days)
        if err != nil || days <= 0 || days > domain.MaxPremiumPlanDurationDays {
                return months * 30
        }
        return days
}
