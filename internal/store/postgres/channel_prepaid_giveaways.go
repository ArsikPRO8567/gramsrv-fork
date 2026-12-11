package postgres

import (
        "context"
        "crypto/rand"
        "encoding/binary"
        "encoding/json"
        "fmt"

        "github.com/jackc/pgx/v5"

        "telesrv/internal/domain"
)

// Предоплаченные розыгрыши канала (раунд 60): хранение записей, выдача списка
// для boostsStatus и атомарное потребление при запуске
// payments.launchPrepaidGiveaway.

func newPrepaidGiveawayID() (int64, error) {
        var raw [8]byte
        if _, err := rand.Read(raw[:]); err != nil {
                return 0, err
        }
        id := int64(binary.LittleEndian.Uint64(raw[:])) & (1<<62 - 1)
        if id <= 0 {
                id = int64(binary.LittleEndian.Uint64(raw[:2])) + 1
        }
        return id, nil
}

const prepaidGiveawayColumns = `id, giveaway_id, channel_id, kind, months, quantity, stars, boosts, status,
created_by, EXTRACT(EPOCH FROM created_at)::bigint, COALESCE(launched_by, 0), COALESCE(EXTRACT(EPOCH FROM launched_at), 0)::bigint,
COALESCE(launch_message_id, 0)`

func scanPrepaidGiveaway(scan func(dest ...any) error) (domain.ChannelPrepaidGiveaway, error) {
        var g domain.ChannelPrepaidGiveaway
        var kind, status string
        if err := scan(&g.ID, &g.GiveawayID, &g.ChannelID, &kind, &g.Months, &g.Quantity, &g.Stars, &g.Boosts,
                &status, &g.CreatedBy, &g.CreatedAt, &g.LaunchedBy, &g.LaunchedAt, &g.LaunchMessageID); err != nil {
                return domain.ChannelPrepaidGiveaway{}, err
        }
        g.Kind = domain.PrepaidGiveawayKind(kind)
        g.Status = domain.PrepaidGiveawayStatus(status)
        return g, nil
}

// CreatePrepaidGiveaway создаёт предоплаченный розыгрыш для канала (админка).
func (s *ChannelStore) CreatePrepaidGiveaway(ctx context.Context, g domain.ChannelPrepaidGiveaway) (domain.ChannelPrepaidGiveaway, error) {
        if s == nil || s.db == nil || !g.Valid() {
                return domain.ChannelPrepaidGiveaway{}, domain.ErrPrepaidGiveawayInvalid
        }
        giveawayID, err := newPrepaidGiveawayID()
        if err != nil {
                return domain.ChannelPrepaidGiveaway{}, err
        }
        g.GiveawayID = giveawayID
        g.Status = domain.PrepaidGiveawayAvailable
        row := s.db.QueryRow(ctx, `
INSERT INTO channel_prepaid_giveaways
        (giveaway_id, channel_id, kind, months, quantity, stars, boosts, status, created_by)
VALUES($1,$2,$3,$4,$5,$6,$7,'available',$8)
RETURNING `+prepaidGiveawayColumns,
                g.GiveawayID, g.ChannelID, string(g.Kind), g.Months, g.Quantity, g.Stars, g.Boosts, g.CreatedBy)
        out, err := scanPrepaidGiveaway(row.Scan)
        if err != nil {
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("create prepaid giveaway: %w", err)
        }
        return out, nil
}

// ListPrepaidGiveaways возвращает записи канала (новые сначала); статус
// опционально фильтруется непустым значением.
func (s *ChannelStore) ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error) {
        if s == nil || s.db == nil || channelID <= 0 {
                return nil, domain.ErrPrepaidGiveawayInvalid
        }
        if limit <= 0 || limit > 200 {
                limit = 100
        }
        query := "SELECT " + prepaidGiveawayColumns + " FROM channel_prepaid_giveaways WHERE channel_id = $1"
        args := []any{channelID}
        if status != "" {
                query += " AND status = $2"
                args = append(args, string(status))
        }
        query += " ORDER BY id DESC LIMIT $3"
        args = append(args, limit)
        pgRows, err := s.db.Query(ctx, query, args...)
        if err != nil {
                return nil, fmt.Errorf("list prepaid giveaways: %w", err)
        }
        defer pgRows.Close()
        out := make([]domain.ChannelPrepaidGiveaway, 0, 4)
        for pgRows.Next() {
                g, err := scanPrepaidGiveaway(pgRows.Scan)
                if err != nil {
                        return nil, err
                }
                out = append(out, g)
        }
        return out, pgRows.Err()
}

// GetPrepaidGiveawayByID читает одну запись по публичному giveaway_id.
func (s *ChannelStore) GetPrepaidGiveawayByID(ctx context.Context, giveawayID int64) (domain.ChannelPrepaidGiveaway, error) {
        row := s.db.QueryRow(ctx,
                "SELECT "+prepaidGiveawayColumns+" FROM channel_prepaid_giveaways WHERE giveaway_id = $1", giveawayID)
        g, err := scanPrepaidGiveaway(row.Scan)
        if err != nil {
                return domain.ChannelPrepaidGiveaway{}, domain.ErrPrepaidGiveawayUnavailable
        }
        return g, nil
}

// starsGiveawayPurposeJSON сериализует полный снимок цели звёздного розыгрыша
// (StarsGiveawayPurchase с тегами boost_peer/users/per_user_stars/until_date/
// winners_are_visible/…) плюс служебные ключи (prepaid). Раунд 67: раньше
// предоплаченный запуск сохранял только {prepaid,users,per_user,yearly_boosts},
// из-за чего completeStarsGiveaway не видел winners_are_visible/until_date/
// only_new_subscribers/countries (в итогах был пустой список победителей и
// нулевая until_date), а GetStarsGiveawayInfo отбрасывал кампанию без
// boost_peer и отвечал 406 STARS_FORM_AMOUNT_MISMATCH.
func starsGiveawayPurposeJSON(purpose domain.StarsGiveawayPurchase, extra map[string]any) ([]byte, error) {
        raw, err := json.Marshal(purpose)
        if err != nil {
                return nil, err
        }
        obj := map[string]any{}
        if err := json.Unmarshal(raw, &obj); err != nil {
                return nil, err
        }
        for key, value := range extra {
                obj[key] = value
        }
        return json.Marshal(obj)
}

// LaunchPrepaidStarsGiveaway атомарно потребляет предоплаченный звёздный
// розыгрыш: публикует сервисное сообщение messageActionGiveawayLaunch, затем
// карточку messageMediaGiveaway, создаёт запись кампании stars_giveaways и
// переводит запись в статус launched.
func (s *StarsPurchaseStore) LaunchPrepaidStarsGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error) {
        if s == nil || s.db == nil || s.channels == nil || prepaid.Kind != domain.PrepaidGiveawayStars ||
                prepaid.Status != domain.PrepaidGiveawayAvailable || prepaid.ChannelID != giveaway.BoostPeer.ID ||
                giveaway.UntilDate <= date || prepaid.PerUserStars() <= 0 {
                return domain.StarsPurchaseResult{}, domain.ErrPrepaidGiveawayUnavailable
        }
        result := domain.StarsPurchaseResult{TransactionID: fmt.Sprintf("prepaid-stars-giveaway:%d", prepaid.GiveawayID)}
        // Раунд 67: официальный порядок публикаций — сначала
        // messageActionGiveawayLaunch, затем карточка (дампы официального сервера).
        // Ошибка пуша не отменяет запуск карточки.
        _ = s.sendGiveawayLaunchMessage(ctx, launcherUserID, prepaid.ChannelID, prepaid.Stars, date)
        sendReq := domain.SendChannelMessageRequest{
                UserID: launcherUserID, ChannelID: prepaid.ChannelID,
                RandomID: giveaway.RandomID, Date: date,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGiveaway, Giveaway: &domain.MessageGiveaway{
                        OnlyNewSubscribers: giveaway.OnlyNewSubscribers, WinnersAreVisible: giveaway.WinnersAreVisible,
                        Channels: starsGiveawayChannelIDs(giveaway), CountriesISO2: append([]string(nil), giveaway.CountriesISO2...),
                        PrizeDescription: giveaway.PrizeDescription, Quantity: prepaid.Quantity, Stars: prepaid.Stars, UntilDate: giveaway.UntilDate,
                }},
        }
        hooks := channelSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, _ *domain.SendChannelMessageRequest) error {
                        // Синтетическая форма: stars_giveaways ссылаются FK на
                        // stars_purchase_forms. Prepaid-запуск не создаёт оплату, поэтому
                        // форма минимально валидна (kind=giveaway, amount=1 цент).
                        // Раунд 67: purpose_json несёт полный снимок цели — иначе
                        // завершение не знает winners_are_visible/until_date и статус
                        // getGiveawayInfo отбрасывает кампанию (406).
                        formPurpose := giveaway
                        formPurpose.Users = prepaid.Quantity
                        formPurpose.PerUserStars = prepaid.PerUserStars()
                        purposeJSON, err := starsGiveawayPurposeJSON(formPurpose, map[string]any{
                                "prepaid": prepaid.GiveawayID,
                        })
                        if err != nil {
                                return err
                        }
                        formID, err := newStarsPurchaseFormID()
                        if err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `INSERT INTO stars_purchase_forms
        (buyer_user_id,form_id,kind,purpose_json,stars,currency,amount,issued_at,expires_at)
VALUES($1,$2,'giveaway',$3,$4,'USD',1,$5,$6)`,
                                launcherUserID, formID, purposeJSON, prepaid.Stars, date, date+600); err != nil {
                                return fmt.Errorf("insert prepaid giveaway form: %w", err)
                        }
                        result.TransactionID = fmt.Sprintf("prepaid-stars-giveaway:%d:%d", prepaid.GiveawayID, formID)
                        result.PrepaidFormID = formID
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendChannelMessageResult) error {
                        if sent.Message.ID <= 0 || sent.Event.Pts <= 0 || sent.Event.PtsCount != 1 {
                                return fmt.Errorf("launch prepaid stars giveaway: invalid channel send receipt")
                        }
                        // Потребление записи должно увидеть её прежний статус: конкурентный
                        // запуск той же записи другим админом не вернёт UPDATE-строку.
                        tag, err := tx.Exec(ctx, `
UPDATE channel_prepaid_giveaways
SET status='launched', launched_by=$2, launched_at=now(), updated_at=now()
WHERE giveaway_id=$1 AND status='available'`, prepaid.GiveawayID, launcherUserID)
                        if err != nil {
                                return fmt.Errorf("consume prepaid giveaway: %w", err)
                        }
                        if tag.RowsAffected() != 1 {
                                return domain.ErrPrepaidGiveawayUnavailable
                        }
                        formPurpose := giveaway
                        formPurpose.Users = prepaid.Quantity
                        formPurpose.PerUserStars = prepaid.PerUserStars()
                        purposeJSON, err := starsGiveawayPurposeJSON(formPurpose, map[string]any{
                                "prepaid": prepaid.GiveawayID,
                        })
                        if err != nil {
                                return err
                        }
                        _, err = tx.Exec(ctx, `
INSERT INTO stars_giveaways
        (buyer_user_id,form_id,channel_id,launch_message_id,random_id,stars,users,per_user_stars,yearly_boosts,
         until_date,purpose_json,state,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'active',$12)`,
                                launcherUserID, result.PrepaidFormID, prepaid.ChannelID, sent.Message.ID, giveaway.RandomID,
                                prepaid.Stars, prepaid.Quantity, prepaid.PerUserStars(), giveaway.YearlyBoosts, giveaway.UntilDate,
                                purposeJSON, date)
                        if err != nil {
                                return fmt.Errorf("insert prepaid giveaway campaign: %w", err)
                        }
                        result.ChannelSend = sent
                        return nil
                },
        }
        sent, err := s.channels.sendChannelMessageWithHooks(ctx, sendReq, hooks)
        if err != nil {
                return domain.StarsPurchaseResult{}, err
        }
        result.ChannelSend = sent
        return result, nil
}

// LaunchPrepaidPremiumGiveaway атомарно потребляет предоплаченный
// подписочный (premium) розыгрыш: публикует messageActionGiveawayLaunch, затем
// messageMediaGiveaway с months в канале, создаёт запись кампании
// premium_giveaways (воркер разыграет победителей после until_date — тот же
// жизненный цикл, что у оплаченного розыгрыша) и переводит запись в статус
// launched. Раунд 64: раньше предоплаченный premium-розыгрыш только публиковал
// сообщение — кампания не создавалась и победители не разыгрывались никогда.
func (s *StarsPurchaseStore) LaunchPrepaidPremiumGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error) {
        if s == nil || s.db == nil || s.channels == nil || prepaid.Kind != domain.PrepaidGiveawayPremium ||
                prepaid.Status != domain.PrepaidGiveawayAvailable || prepaid.ChannelID != giveaway.BoostPeer.ID ||
                giveaway.UntilDate <= date || prepaid.Months <= 0 || prepaid.Quantity <= 0 {
                return domain.StarsPurchaseResult{}, domain.ErrPrepaidGiveawayUnavailable
        }
        result := domain.StarsPurchaseResult{TransactionID: fmt.Sprintf("prepaid-premium-giveaway:%d", prepaid.GiveawayID)}
        // Раунд 67: официальный порядок — launch-сообщение перед карточкой.
        _ = s.sendGiveawayLaunchMessage(ctx, launcherUserID, prepaid.ChannelID, 0, date)
        sendReq := domain.SendChannelMessageRequest{
                UserID: launcherUserID, ChannelID: prepaid.ChannelID,
                RandomID: giveaway.RandomID, Date: date,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGiveaway, Giveaway: &domain.MessageGiveaway{
                        OnlyNewSubscribers: giveaway.OnlyNewSubscribers, WinnersAreVisible: giveaway.WinnersAreVisible,
                        Channels: starsGiveawayChannelIDs(giveaway), CountriesISO2: append([]string(nil), giveaway.CountriesISO2...),
                        PrizeDescription: giveaway.PrizeDescription, Quantity: prepaid.Quantity,
                        Months: prepaid.Months, Stars: 0, UntilDate: giveaway.UntilDate,
                }},
        }
        countriesJSON, _ := json.Marshal(giveaway.CountriesISO2)
        purposeJSON, _ := json.Marshal(map[string]any{
                "prepaid":      prepaid.GiveawayID,
                "users":        prepaid.Quantity,
                "months":       prepaid.Months,
                "prepaid_kind": string(domain.PrepaidGiveawayPremium),
        })
        hooks := channelSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, _ *domain.SendChannelMessageRequest) error {
                        // Синтетическая форма: premium_giveaways ссылаются FK на
                        // stars_purchase_forms; shape-констрейнт kind='premium_giveaway'
                        // требует stars>0/amount>0/3-буквенную валюту/expiry=issued+600.
                        formID, err := newStarsPurchaseFormID()
                        if err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `INSERT INTO stars_purchase_forms
        (buyer_user_id,form_id,kind,purpose_json,stars,currency,amount,issued_at,expires_at)
VALUES($1,$2,'premium_giveaway',$3,$4,'USD',1,$5,$6)`,
                                launcherUserID, formID, purposeJSON, int64(prepaid.Months*prepaid.Quantity), date, date+600); err != nil {
                                return fmt.Errorf("insert prepaid premium giveaway form: %w", err)
                        }
                        result.TransactionID = fmt.Sprintf("prepaid-premium-giveaway:%d:%d", prepaid.GiveawayID, formID)
                        result.PrepaidFormID = formID
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendChannelMessageResult) error {
                        if sent.Message.ID <= 0 || sent.Event.Pts <= 0 || sent.Event.PtsCount != 1 {
                                return fmt.Errorf("launch prepaid premium giveaway: invalid channel send receipt")
                        }
                        // Потребление записи должно увидеть прежний статус: конкурентный
                        // запуск той же записи другим админом не вернёт UPDATE-строку.
                        tag, err := tx.Exec(ctx, `
UPDATE channel_prepaid_giveaways
SET status='launched', launched_by=$2, launched_at=now(), updated_at=now()
WHERE giveaway_id=$1 AND status='available'`, prepaid.GiveawayID, launcherUserID)
                        if err != nil {
                                return fmt.Errorf("consume prepaid premium giveaway: %w", err)
                        }
                        if tag.RowsAffected() != 1 {
                                return domain.ErrPrepaidGiveawayUnavailable
                        }
                        if _, err := tx.Exec(ctx, `
INSERT INTO premium_giveaways
        (buyer_user_id,form_id,channel_id,launch_message_id,random_id,months,users,until_date,
         only_new_subscribers,winners_are_visible,prize_description,countries_json,purpose_json,state,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'active',to_timestamp($14))`,
                                launcherUserID, result.PrepaidFormID, prepaid.ChannelID, sent.Message.ID, giveaway.RandomID,
                                prepaid.Months, prepaid.Quantity, giveaway.UntilDate,
                                giveaway.OnlyNewSubscribers, giveaway.WinnersAreVisible, giveaway.PrizeDescription,
                                countriesJSON, purposeJSON, date); err != nil {
                                return fmt.Errorf("insert prepaid premium giveaway campaign: %w", err)
                        }
                        result.ChannelSend = sent
                        return nil
                },
        }
        sent, err := s.channels.sendChannelMessageWithHooks(ctx, sendReq, hooks)
        if err != nil {
                return domain.StarsPurchaseResult{}, err
        }
        result.ChannelSend = sent
        return result, nil
}
