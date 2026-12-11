package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// channelGiveawayRow — скалярная проекция строки channel_giveaways.
type channelGiveawayRow struct {
	ID                     int64
	BuyerUserID            int64
	ChannelID              int64
	Kind                   string
	Months                 int
	Stars                  int64
	PerUserStars           int64
	Quantity               int
	UntilDate              int
	OnlyNewSubscribers     bool
	WinnersVisible         bool
	PrizeDescription       string
	AdditionalPeers        []byte
	CountriesISO2          []byte
	RandomID               int64
	LaunchServiceMessageID int
	LaunchMessageID        int
	ResultsMessageID       int
	State                  string
	Winners                []byte
	CreatedAt              int
	PurposeJSON            []byte
}

func scanChannelGiveawayRow(scan func(dest ...any) error) (channelGiveawayRow, error) {
	var row channelGiveawayRow
	err := scan(&row.ID, &row.BuyerUserID, &row.ChannelID, &row.Kind, &row.Months, &row.Stars,
		&row.PerUserStars, &row.Quantity, &row.UntilDate, &row.OnlyNewSubscribers, &row.WinnersVisible,
		&row.PrizeDescription, &row.AdditionalPeers, &row.CountriesISO2, &row.RandomID,
		&row.LaunchServiceMessageID, &row.LaunchMessageID, &row.ResultsMessageID, &row.State,
		&row.Winners, &row.CreatedAt, &row.PurposeJSON)
	return row, err
}

func (r channelGiveawayRow) domain() (domain.ChannelGiveaway, error) {
	out := domain.ChannelGiveaway{
		ID:                     r.ID,
		BuyerUserID:            r.BuyerUserID,
		ChannelID:              r.ChannelID,
		Kind:                   domain.ChannelGiveawayKind(r.Kind),
		Months:                 r.Months,
		Stars:                  r.Stars,
		PerUserStars:           r.PerUserStars,
		Quantity:               r.Quantity,
		UntilDate:              r.UntilDate,
		OnlyNewSubscribers:     r.OnlyNewSubscribers,
		WinnersVisible:         r.WinnersVisible,
		PrizeDescription:       r.PrizeDescription,
		RandomID:               r.RandomID,
		LaunchServiceMessageID: r.LaunchServiceMessageID,
		LaunchMessageID:        r.LaunchMessageID,
		ResultsMessageID:       r.ResultsMessageID,
		State:                  domain.ChannelGiveawayState(r.State),
		CreatedAt:              r.CreatedAt,
	}
	if err := json.Unmarshal(r.AdditionalPeers, &out.AdditionalPeers); err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("decode giveaway additional peers: %w", err)
	}
	if err := json.Unmarshal(r.CountriesISO2, &out.CountriesISO2); err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("decode giveaway countries: %w", err)
	}
	if err := json.Unmarshal(r.Winners, &out.Winners); err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("decode giveaway winners: %w", err)
	}
	var purpose struct {
		Currency string `json:"currency"`
		Amount   int64  `json:"amount"`
	}
	if len(r.PurposeJSON) > 0 {
		if err := json.Unmarshal(r.PurposeJSON, &purpose); err == nil {
			out.PurposeCurrency, out.PurposeAmount = purpose.Currency, purpose.Amount
		}
	}
	return out, nil
}

const channelGiveawayColumns = `id,buyer_user_id,channel_id,kind,months,stars,per_user_stars,quantity,
until_date,only_new_subscribers,winners_visible,prize_description,additional_peers,countries_iso2,
random_id,launch_service_message_id,launch_message_id,results_message_id,state,winners,created_at,purpose_json`

// CreateChannelGiveaway вставляет кампанию после публикации запуска. Повтор
// того же random_id возвращает существующую кампанию (идемпотентность запуска).
func (s *StarsPurchaseStore) CreateChannelGiveaway(ctx context.Context, giveaway domain.ChannelGiveaway) (domain.ChannelGiveaway, error) {
	if s == nil || s.db == nil || !giveaway.ValidLaunch(giveaway.CreatedAt) || giveaway.LaunchMessageID <= 0 {
		return domain.ChannelGiveaway{}, domain.ErrStarsPurchaseFormInvalid
	}
	peersSlice := make([]domain.Peer, 0, len(giveaway.AdditionalPeers))
	peersSlice = append(peersSlice, giveaway.AdditionalPeers...)
	peers, err := json.Marshal(peersSlice)
	if err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("encode giveaway additional peers: %w", err)
	}
	countriesSlice := make([]string, 0, len(giveaway.CountriesISO2))
	countriesSlice = append(countriesSlice, giveaway.CountriesISO2...)
	countries, err := json.Marshal(countriesSlice)
	if err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("encode giveaway countries: %w", err)
	}
	purpose := map[string]any{}
	if giveaway.PurposeCurrency != "" {
		purpose["currency"] = giveaway.PurposeCurrency
		purpose["amount"] = giveaway.PurposeAmount
	}
	if giveaway.Kind == domain.ChannelGiveawayKindStars {
		// Звёздные кампании сохраняют исходную финансовую форму purpose —
		// идентичную stars_giveaways, чтобы административные выборки совпадали.
		purpose = map[string]any{
			"boost_peer":           domain.Peer{Type: domain.PeerTypeChannel, ID: giveaway.ChannelID},
			"additional_peers":     giveaway.AdditionalPeers,
			"countries_iso2":       giveaway.CountriesISO2,
			"prize_description":    giveaway.PrizeDescription,
			"only_new_subscribers": giveaway.OnlyNewSubscribers,
			"winners_are_visible":  giveaway.WinnersVisible,
			"random_id":            giveaway.RandomID,
			"until_date":           giveaway.UntilDate,
			"users":                giveaway.Quantity,
			"per_user_stars":       giveaway.PerUserStars,
		}
	}
	purposeJSON, err := json.Marshal(purpose)
	if err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("encode giveaway purpose: %w", err)
	}
	winnersJSON := []byte("[]")
	var id int64
	err = s.db.QueryRow(ctx, `
INSERT INTO channel_giveaways
        (buyer_user_id,channel_id,kind,months,stars,per_user_stars,quantity,until_date,
         only_new_subscribers,winners_visible,prize_description,additional_peers,countries_iso2,
         random_id,launch_service_message_id,launch_message_id,state,created_at,purpose_json,winners)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'active',$17,$18,$19::jsonb)
ON CONFLICT (buyer_user_id,channel_id,random_id) WHERE random_id <> 0 DO UPDATE SET random_id=EXCLUDED.random_id
RETURNING id`,
		giveaway.BuyerUserID, giveaway.ChannelID, string(giveaway.Kind), giveaway.Months, giveaway.Stars,
		giveaway.PerUserStars, giveaway.Quantity, giveaway.UntilDate, giveaway.OnlyNewSubscribers,
		giveaway.WinnersVisible, giveaway.PrizeDescription, peers, countries, giveaway.RandomID,
		giveaway.LaunchServiceMessageID, giveaway.LaunchMessageID, giveaway.CreatedAt,
		purposeJSON, winnersJSON).Scan(&id)
	if err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("insert channel giveaway: %w", err)
	}
	giveaway.ID = id
	giveaway.State = domain.ChannelGiveawayActive
	giveaway.Winners = nil
	return giveaway, nil
}

// ChannelGiveawayByLaunchMessage возвращает кампанию по карточке запуска.
func (s *StarsPurchaseStore) ChannelGiveawayByLaunchMessage(ctx context.Context, channelID int64, messageID int) (domain.ChannelGiveaway, bool, error) {
	if s == nil || s.db == nil || channelID <= 0 || messageID <= 0 {
		return domain.ChannelGiveaway{}, false, domain.ErrStarsPurchaseFormInvalid
	}
	row, err := scanChannelGiveawayRow(func(dest ...any) error {
		return s.db.QueryRow(ctx, `SELECT `+channelGiveawayColumns+`
FROM channel_giveaways WHERE channel_id=$1 AND launch_message_id=$2`, channelID, messageID).Scan(dest...)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ChannelGiveaway{}, false, nil
	}
	if err != nil {
		return domain.ChannelGiveaway{}, false, fmt.Errorf("load channel giveaway: %w", err)
	}
	giveaway, err := row.domain()
	return giveaway, true, err
}

// errGiveawayNotDue помечает пропущенную кампанию в CompleteDueChannelGiveaways.
var errGiveawayNotDue = errors.New("giveaway is not due")

// CompleteDueChannelGiveaways завершает истёкшие активные кампании канала:
// блокирует строку, выбирает победителей (боты, админы и неактивные члены
// исключены), начисляет призы и публикует результаты. Победительские
// service-сообщения отправляются после фиксации (см. sendGiveawayWinnerMessages).
func (s *StarsPurchaseStore) CompleteDueChannelGiveaways(ctx context.Context, channelID int64, now int) ([]domain.ChannelGiveawayCompletion, error) {
	if s == nil || s.db == nil || s.channels == nil || channelID <= 0 || now <= 0 {
		return nil, domain.ErrStarsPurchaseFormInvalid
	}
	rows, err := s.db.Query(ctx, `SELECT `+channelGiveawayColumns+`
FROM channel_giveaways WHERE channel_id=$1 AND state='active' AND until_date<=$2
ORDER BY id`, channelID, now)
	if err != nil {
		return nil, fmt.Errorf("list due channel giveaways: %w", err)
	}
	defer rows.Close()
	var due []domain.ChannelGiveaway
	for rows.Next() {
		row, scanErr := scanChannelGiveawayRow(rows.Scan)
		if scanErr != nil {
			return nil, scanErr
		}
		giveaway, convErr := row.domain()
		if convErr != nil {
			return nil, convErr
		}
		due = append(due, giveaway)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []domain.ChannelGiveawayCompletion
	for _, giveaway := range due {
		completion, completed, completeErr := s.completeOneChannelGiveaway(ctx, giveaway, now)
		if completeErr != nil {
			return nil, completeErr
		}
		if completed {
			out = append(out, completion)
		}
	}
	return out, nil
}

// completeOneChannelGiveaway атомарно завершает одну кампанию: tx-якорь —
// публикация результатов; выбор победителей и начисление призов выполняются
// в before-хуке той же транзакции.
func (s *StarsPurchaseStore) completeOneChannelGiveaway(ctx context.Context, giveaway domain.ChannelGiveaway, now int) (domain.ChannelGiveawayCompletion, bool, error) {
	var completion domain.ChannelGiveawayCompletion
	completion.Giveaway = giveaway
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:channel-giveaway-results:v1:%d:%d", giveaway.ID, giveaway.UntilDate)))
	sendReq := domain.SendChannelMessageRequest{
		UserID:                 giveaway.BuyerUserID,
		ChannelID:              giveaway.ChannelID,
		RandomID:               lifecycleCommandRandomID("giveaway-results", giveaway.ID),
		Date:                   now,
		IdempotencyFingerprint: fingerprint[:],
		// Заготовка проходит проверку непустого сообщения (before-хук заменяет
		// её на итоговую форму результатов внутри транзакции).
		Action: &domain.ChannelMessageAction{
			Type:                   domain.ChannelActionGiveawayResults,
			GiveawayStars:          giveaway.Kind == domain.ChannelGiveawayKindStars,
			GiveawayWinnersCount:   giveaway.Quantity,
			GiveawayUnclaimedCount: 0,
		},
		// Ответ на карточку запуска задаётся заранее: resolveChannelReply
		// читает запрос до before-хука.
		ReplyTo: &domain.MessageReply{MessageID: giveaway.LaunchMessageID},
	}
	var winners []int64
	unclaimed := 0
	hooks := channelSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, req *domain.SendChannelMessageRequest) error {
			var state string
			err := tx.QueryRow(ctx, `SELECT state FROM channel_giveaways WHERE id=$1 FOR UPDATE`, giveaway.ID).Scan(&state)
			if errors.Is(err, pgx.ErrNoRows) {
				return errGiveawayNotDue
			}
			if err != nil {
				return fmt.Errorf("lock channel giveaway: %w", err)
			}
			if state != string(domain.ChannelGiveawayActive) {
				return errGiveawayNotDue
			}
			winners, unclaimed, err = selectGiveawayWinners(ctx, tx, giveaway)
			if err != nil {
				return err
			}
			if err := distributeGiveawayPrizes(ctx, tx, giveaway, winners, now); err != nil {
				return err
			}
			// Официальный порядок отображения результатов:
			// winners_visible → сообщение с media=messageMediaGiveawayResults,
			// иначе — service-сообщение messageActionGiveawayResults только с
			// количеством победителей и нераспределённых призов.
			if giveaway.WinnersVisible {
				// Раунд 67: заготовка service-действия обязательна сбрасывается —
				// сообщение с Action и Media одновременно проектируется как
				// MessageService, и карточка с победителями терялась.
				req.Action = nil
				req.Media = &domain.MessageMedia{Kind: domain.MessageMediaKindGiveawayResults,
					GiveawayResults: &domain.MessageGiveawayResults{
						ChannelID:          giveaway.ChannelID,
						LaunchMsgID:        giveaway.LaunchMessageID,
						WinnersCount:       len(winners),
						UnclaimedCount:     unclaimed,
						Winners:            winners,
						UntilDate:          giveaway.UntilDate,
						Months:             giveaway.Months,
						Stars:              giveaway.Stars,
						PrizeDescription:   giveaway.PrizeDescription,
						OnlyNewSubscribers: giveaway.OnlyNewSubscribers,
					}}
			} else {
				req.Action = &domain.ChannelMessageAction{Type: domain.ChannelActionGiveawayResults,
					GiveawayStars:          giveaway.Kind == domain.ChannelGiveawayKindStars,
					GiveawayWinnersCount:   len(winners),
					GiveawayUnclaimedCount: unclaimed}
			}
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendChannelMessageResult) error {
			winnersJSON, err := json.Marshal(winners)
			if err != nil {
				return fmt.Errorf("encode giveaway winners: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE channel_giveaways
SET state='completed',winners=$2::jsonb,results_message_id=$3,completed_at=$4
WHERE id=$1`,
				giveaway.ID, winnersJSON, sent.Message.ID, now); err != nil {
				return fmt.Errorf("complete channel giveaway: %w", err)
			}
			return nil
		},
	}
	sent, err := s.channels.sendChannelMessageWithHooks(ctx, sendReq, hooks)
	if errors.Is(err, errGiveawayNotDue) {
		return domain.ChannelGiveawayCompletion{}, false, nil
	}
	if err != nil {
		return domain.ChannelGiveawayCompletion{}, false, err
	}
	if sent.Duplicate {
		return domain.ChannelGiveawayCompletion{}, false, nil
	}
	completion.Winners = winners
	completion.UnclaimedCount = unclaimed
	completion.ResultsSend = sent
	// Победительские сообщения идут после фиксации: призы уже начислены
	// (транзакция выше), сообщения — идемпотентные уведомления.
	if err := s.sendGiveawayWinnerMessages(ctx, giveaway, winners, now); err != nil {
		return domain.ChannelGiveawayCompletion{}, false, err
	}
	return completion, true, nil
}

// selectGiveawayWinners выбирает до Quantity случайных подходящих участников:
// активные члены ВСЕХ каналов розыгрыша (буст + дополнительные), не боты,
// не админы; при only_new_subscribers — подписавшиеся после создания.
func selectGiveawayWinners(ctx context.Context, tx pgx.Tx, giveaway domain.ChannelGiveaway) ([]int64, int, error) {
	channels := make([]int64, 0, 1+len(giveaway.AdditionalPeers))
	channels = append(channels, giveaway.ChannelID)
	for _, peer := range giveaway.AdditionalPeers {
		if peer.Type == domain.PeerTypeChannel && peer.ID > 0 {
			channels = append(channels, peer.ID)
		}
	}
	countries := make([]string, 0, len(giveaway.CountriesISO2))
	for _, code := range giveaway.CountriesISO2 {
		if len(code) == 2 {
			countries = append(countries, code)
		}
	}
	if countries == nil {
		countries = []string{}
	}
	rows, err := tx.Query(ctx, `
WITH eligible AS (
    SELECT cm.user_id
    FROM channel_members cm
    JOIN users u ON u.id = cm.user_id
    WHERE cm.channel_id = ANY($1) AND cm.status = 'active'
      AND cm.role NOT IN ('creator', 'admin')
      AND NOT u.is_bot
      AND ($3::boolean = false OR cm.joined_at <= 0 OR cm.joined_at > $4)
      AND (
        cardinality($5::text[]) = 0 OR
        COALESCE((SELECT cc.iso2 FROM country_codes cc
                  WHERE cc.country_code = u.country_code ORDER BY cc.id LIMIT 1), '') = ANY($5::text[])
      )
    GROUP BY cm.user_id
    HAVING count(DISTINCT cm.channel_id) = $2
)
SELECT user_id FROM eligible ORDER BY random() LIMIT $6`,
		channels, len(channels), giveaway.OnlyNewSubscribers, giveaway.CreatedAt,
		countries, giveaway.Quantity)
	if err != nil {
		return nil, 0, fmt.Errorf("select giveaway winners: %w", err)
	}
	defer rows.Close()
	var winners []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		winners = append(winners, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	unclaimed := giveaway.Quantity - len(winners)
	if unclaimed < 0 {
		unclaimed = 0
	}
	return winners, unclaimed, nil
}

// distributeGiveawayPrizes начисляет призы победителям в той же транзакции:
// звёзды — ledger + баланс; Premium — entitlement source='giveaway' с
// продлением от текущего срока подписки.
func distributeGiveawayPrizes(ctx context.Context, tx pgx.Tx, giveaway domain.ChannelGiveaway, winners []int64, now int) error {
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: giveaway.ChannelID}
	switch giveaway.Kind {
	case domain.ChannelGiveawayKindStars:
		for _, winner := range winners {
			if _, err := tx.Exec(ctx, `
INSERT INTO stars_balances (user_id,balance,updated_at) VALUES($1,$2,now())
ON CONFLICT (user_id) DO UPDATE
SET balance=stars_balances.balance+EXCLUDED.balance, updated_at=now()`,
				winner, giveaway.PerUserStars); err != nil {
				return fmt.Errorf("credit giveaway stars: %w", err)
			}
			if err := insertStarsTxn(ctx, tx, winner, giveaway.PerUserStars, domain.StarsReasonGiveawayPrize,
				peer, now, "", ""); err != nil {
				return err
			}
		}
	case domain.ChannelGiveawayKindPremium:
		durationDays := giveaway.Months * 30
		for _, winner := range winners {
			var startsAt int64
			if err := tx.QueryRow(ctx, `
SELECT COALESCE(EXTRACT(EPOCH FROM premium_expires_at)::bigint, 0) FROM users WHERE id=$1 FOR UPDATE`,
				winner).Scan(&startsAt); err != nil {
				return fmt.Errorf("load winner premium: %w", err)
			}
			if startsAt < int64(now) {
				startsAt = int64(now)
			}
			expiresAt := startsAt + int64(durationDays)*86400
			if _, err := tx.Exec(ctx, `
INSERT INTO premium_entitlements
        (user_id,source,source_user_id,months,duration_days,starts_at,expires_at,status,command_key,reason)
VALUES($1,'giveaway',$2,$3,$4,to_timestamp($5),to_timestamp($6),'active',$7,'')
ON CONFLICT DO NOTHING`,
				winner, giveaway.BuyerUserID, giveaway.Months, durationDays, startsAt, expiresAt,
				fmt.Sprintf("giveaway:%d:%d", giveaway.ID, winner)); err != nil {
				return fmt.Errorf("grant giveaway premium: %w", err)
			}
			if _, err := tx.Exec(ctx, `
UPDATE users SET premium_expires_at=to_timestamp($2),premium_updated_at=to_timestamp($3),updated_at=now()
WHERE id=$1`, winner, expiresAt, now); err != nil {
				return fmt.Errorf("extend winner premium: %w", err)
			}
		}
	}
	return nil
}

// sendGiveawayWinnerMessages отправляет победителям официальные уведомления от
// 777000: звёзды — messageActionPrizeStars, Premium — messageActionGiftCode
// (via_giveaway=true) с ценой из инвойса запуска (клиент не показывает
// заглушку «стоимостью 0»).
func (s *StarsPurchaseStore) sendGiveawayWinnerMessages(ctx context.Context, giveaway domain.ChannelGiveaway, winners []int64, now int) error {
	if s.messages == nil {
		return nil
	}
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: giveaway.ChannelID}
	for _, winner := range winners {
		var media *domain.MessageMedia
		switch giveaway.Kind {
		case domain.ChannelGiveawayKindStars:
			media = &domain.MessageMedia{Kind: domain.MessageMediaKindService,
				ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionPrizeStars,
					PrizeStars: &domain.MessagePrizeStarsAction{
						Stars:         giveaway.PerUserStars,
						TransactionID: fmt.Sprintf("giveaway-prize:%d:%d", giveaway.ID, winner),
						BoostPeer:     peer,
						GiveawayMsgID: giveaway.LaunchMessageID,
					}}}
		case domain.ChannelGiveawayKindPremium:
			action := &domain.MessageGiftCodeAction{
				Days:        giveaway.Months * 30,
				Slug:        fmt.Sprintf("giveaway-%d-%d", giveaway.ID, winner),
				ViaGiveaway: true,
				BoostPeer:   peer,
			}
			if giveaway.PurposeCurrency != "" && giveaway.PurposeAmount > 0 {
				action.Currency = giveaway.PurposeCurrency
				action.Amount = giveaway.PurposeAmount
			}
			media = &domain.MessageMedia{Kind: domain.MessageMediaKindService,
				ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftCode,
					GiftCode: action}}
		}
		fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:giveaway-winner:v1:%d:%d", giveaway.ID, winner)))
		req := domain.SendPrivateTextRequest{
			SenderUserID:           domain.OfficialSystemUserID,
			RecipientUserID:        winner,
			RandomID:               lifecycleCommandRandomID("giveaway-winner", giveaway.ID, winner),
			Date:                   now,
			IdempotencyFingerprint: fingerprint[:],
			Media:                  media,
		}
		if _, err := s.messages.SendPrivateText(ctx, req); err != nil {
			return fmt.Errorf("send giveaway winner message: %w", err)
		}
	}
	return nil
}

// LaunchGiveaway публикует официальный запуск розыгрыша (сначала
// messageActionGiveawayLaunch, затем карточка messageMediaGiveaway) и создаёт
// кампанию. Используется Premium-запуском (invoice и prepaid) — звёздный
// запуск продолжает жить в финансовом агрегате purchaseStarsGiveaway.
func (s *StarsPurchaseStore) LaunchGiveaway(ctx context.Context, giveaway domain.ChannelGiveaway) (domain.ChannelGiveaway, domain.SendChannelMessageResult, domain.SendChannelMessageResult, error) {
	if s == nil || s.db == nil || s.channels == nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	launchFingerprint := sha256.Sum256([]byte(fmt.Sprintf(
		"telesrv:channel-giveaway-launch:v1:%d:%d:%d", giveaway.BuyerUserID, giveaway.ChannelID, giveaway.RandomID)))
	launchReq := domain.SendChannelMessageRequest{
		UserID: giveaway.BuyerUserID, ChannelID: giveaway.ChannelID,
		RandomID: lifecycleCommandRandomID("channel-giveaway-launch", giveaway.BuyerUserID, giveaway.ChannelID, giveaway.RandomID),
		Date:     giveaway.CreatedAt,
		// Premium-запуск: stars-флаг не ставится (официальная форма).
		Action:                 &domain.ChannelMessageAction{Type: domain.ChannelActionGiveawayLaunch},
		IdempotencyFingerprint: launchFingerprint[:],
	}
	launchSent, err := s.channels.SendChannelMessage(ctx, launchReq)
	if err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, err
	}
	cardFingerprint := sha256.Sum256([]byte(fmt.Sprintf(
		"telesrv:channel-giveaway-card:v1:%d:%d:%d", giveaway.BuyerUserID, giveaway.ChannelID, giveaway.RandomID)))
	cardReq := domain.SendChannelMessageRequest{
		UserID: giveaway.BuyerUserID, ChannelID: giveaway.ChannelID,
		RandomID: giveaway.RandomID, Date: giveaway.CreatedAt,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGiveaway, Giveaway: &domain.MessageGiveaway{
			OnlyNewSubscribers: giveaway.OnlyNewSubscribers, WinnersAreVisible: giveaway.WinnersVisible,
			Channels: giveawayChannelIDs(giveaway), CountriesISO2: append([]string(nil), giveaway.CountriesISO2...),
			PrizeDescription: giveaway.PrizeDescription, Quantity: giveaway.Quantity,
			Months: giveaway.Months, Stars: giveaway.Stars, UntilDate: giveaway.UntilDate,
		}},
		IdempotencyFingerprint: cardFingerprint[:],
	}
	cardSent, err := s.channels.SendChannelMessage(ctx, cardReq)
	if err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, err
	}
	if cardSent.Duplicate {
		// Повтор запуска с тем же random_id: кампания уже создана при первой
		// отправке — возвращаем её состояние.
		existing, found, findErr := s.ChannelGiveawayByLaunchMessage(ctx, giveaway.ChannelID, cardSent.Message.ID)
		if findErr != nil {
			return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, findErr
		}
		if found {
			return existing, launchSent, cardSent, nil
		}
	}
	created, err := s.CreateChannelGiveaway(ctx, domain.ChannelGiveaway{
		BuyerUserID:            giveaway.BuyerUserID,
		ChannelID:              giveaway.ChannelID,
		Kind:                   giveaway.Kind,
		Months:                 giveaway.Months,
		Stars:                  giveaway.Stars,
		PerUserStars:           giveaway.PerUserStars,
		Quantity:               giveaway.Quantity,
		UntilDate:              giveaway.UntilDate,
		CreatedAt:              giveaway.CreatedAt,
		OnlyNewSubscribers:     giveaway.OnlyNewSubscribers,
		WinnersVisible:         giveaway.WinnersVisible,
		PrizeDescription:       giveaway.PrizeDescription,
		AdditionalPeers:        giveaway.AdditionalPeers,
		CountriesISO2:          giveaway.CountriesISO2,
		PurposeCurrency:        giveaway.PurposeCurrency,
		PurposeAmount:          giveaway.PurposeAmount,
		RandomID:               giveaway.RandomID,
		LaunchServiceMessageID: launchSent.Message.ID,
		LaunchMessageID:        cardSent.Message.ID,
	})
	if err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, err
	}
	return created, launchSent, cardSent, nil
}

func giveawayChannelIDs(giveaway domain.ChannelGiveaway) []int64 {
	ids := make([]int64, 0, 1+len(giveaway.AdditionalPeers))
	ids = append(ids, giveaway.ChannelID)
	for _, peer := range giveaway.AdditionalPeers {
		if peer.Type == domain.PeerTypeChannel && peer.ID > 0 {
			ids = append(ids, peer.ID)
		}
	}
	return ids
}

// IssueGiveawayLaunchForm сохраняет короткоживущую форму запуска
// Premium-розыгрыша (giveaway_launch_forms).
func (s *StarsPurchaseStore) IssueGiveawayLaunchForm(ctx context.Context, form domain.GiveawayLaunchForm) (domain.GiveawayLaunchForm, error) {
	if s == nil || s.db == nil || form.BuyerUserID <= 0 || form.IssuedAt <= 0 ||
		form.ExpiresAt != form.IssuedAt+600 || form.Currency == "" || form.Amount <= 0 ||
		!form.Giveaway.ValidLaunch(form.IssuedAt) {
		return domain.GiveawayLaunchForm{}, domain.ErrStarsPurchaseFormInvalid
	}
	purpose := map[string]any{
		"boost_peer":           domain.Peer{Type: domain.PeerTypeChannel, ID: form.Giveaway.ChannelID},
		"additional_peers":     form.Giveaway.AdditionalPeers,
		"countries_iso2":       form.Giveaway.CountriesISO2,
		"prize_description":    form.Giveaway.PrizeDescription,
		"only_new_subscribers": form.Giveaway.OnlyNewSubscribers,
		"winners_are_visible":  form.Giveaway.WinnersVisible,
		"random_id":            form.Giveaway.RandomID,
		"until_date":           form.Giveaway.UntilDate,
		"quantity":             form.Giveaway.Quantity,
		"months":               form.Giveaway.Months,
		"created_at":           form.Giveaway.CreatedAt,
	}
	purposeJSON, err := json.Marshal(purpose)
	if err != nil {
		return domain.GiveawayLaunchForm{}, fmt.Errorf("encode giveaway launch purpose: %w", err)
	}
	for attempt := 0; attempt < 8; attempt++ {
		formID, err := newStarsPurchaseFormID()
		if err != nil {
			return domain.GiveawayLaunchForm{}, fmt.Errorf("generate giveaway launch form id: %w", err)
		}
		var buyerAny, currencyAny any = form.BuyerUserID, form.Currency
		tag, err := s.db.Exec(ctx, `
INSERT INTO giveaway_launch_forms
        (buyer_user_id,form_id,months,quantity,currency,amount,purpose_json,issued_at,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT DO NOTHING`,
			buyerAny, formID, form.Giveaway.Months, form.Giveaway.Quantity, currencyAny,
			form.Amount, purposeJSON, form.IssuedAt, form.ExpiresAt)
		if err != nil {
			return domain.GiveawayLaunchForm{}, fmt.Errorf("insert giveaway launch form: %w", err)
		}
		if tag.RowsAffected() == 1 {
			form.FormID = formID
			return form, nil
		}
	}
	return domain.GiveawayLaunchForm{}, domain.ErrStarsGiftUnavailable
}

// SettleGiveawayLaunchForm исполняет оплаченную форму запуска: проверяет
// форму, публикует официальный запуск и фиксирует команду идемпотентности.
func (s *StarsPurchaseStore) SettleGiveawayLaunchForm(ctx context.Context, req domain.GiveawayLaunchSettle) (domain.ChannelGiveaway, domain.SendChannelMessageResult, error) {
	if s == nil || s.db == nil || req.BuyerUserID <= 0 || req.FormID == 0 || req.Date <= 0 {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	giveaway := req.Giveaway
	giveaway.CreatedAt = req.Date
	if !giveaway.ValidLaunch(req.Date) || req.Currency == "" || req.Amount <= 0 {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf(
		"telesrv:giveaway-launch:v1:%d:%d:%d:%d:%d:%d:%s:%d",
		req.BuyerUserID, req.FormID, giveaway.ChannelID, giveaway.Months, giveaway.Quantity,
		giveaway.RandomID, req.Currency, req.Amount)))
	// Идемпотентность: команда на (buyer, form_id). Повтор возвращает кампанию.
	var campaignID int64
	err := s.db.QueryRow(ctx, `SELECT campaign_id FROM giveaway_launch_commands
WHERE buyer_user_id=$1 AND form_id=$2`, req.BuyerUserID, req.FormID).Scan(&campaignID)
	if err == nil {
		row, loadErr := s.channelGiveawayByID(ctx, campaignID)
		if loadErr != nil {
			return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, loadErr
		}
		// Карточка при первом запуске сохранялась с card-отпечатком —
		// воспроизводим его точно так же, как внутри LaunchGiveaway.
		cardFingerprint := sha256.Sum256([]byte(fmt.Sprintf(
			"telesrv:channel-giveaway-card:v1:%d:%d:%d", row.BuyerUserID, row.ChannelID, row.RandomID)))
		send, found, sendErr := s.channels.LookupChannelSendReplay(ctx, domain.ChannelSendReplayRequest{
			ChannelID: row.ChannelID, SenderUserID: req.BuyerUserID,
			RandomID: row.RandomID, IdempotencyFingerprint: cardFingerprint[:],
		})
		if sendErr != nil {
			return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, sendErr
		}
		if !found {
			return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
		}
		return row, send, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, fmt.Errorf("load giveaway launch command: %w", err)
	}
	// Форма должна существовать, не истечь и совпадать с снимком цели.
	var storedMonths, storedQuantity int
	var storedCurrency string
	var storedAmount, storedRandomID int64
	var storedIssuedAt, storedExpiresAt int
	var storedPurposeJSON []byte
	err = s.db.QueryRow(ctx, `SELECT months,quantity,currency,amount,
purpose_json->>'random_id',issued_at,expires_at,purpose_json
FROM giveaway_launch_forms WHERE buyer_user_id=$1 AND form_id=$2`, req.BuyerUserID, req.FormID).
		Scan(&storedMonths, &storedQuantity, &storedCurrency, &storedAmount, &storedRandomID,
			&storedIssuedAt, &storedExpiresAt, &storedPurposeJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	if err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, fmt.Errorf("load giveaway launch form: %w", err)
	}
	if req.Date >= storedExpiresAt || storedMonths != giveaway.Months || storedQuantity != giveaway.Quantity ||
		storedCurrency != req.Currency || storedAmount != req.Amount ||
		storedRandomID != giveaway.RandomID {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	giveaway.PurposeCurrency = req.Currency
	giveaway.PurposeAmount = req.Amount
	campaign, _, cardSend, err := s.LaunchGiveaway(ctx, giveaway)
	if err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, err
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO giveaway_launch_commands
        (buyer_user_id,form_id,request_fingerprint,campaign_id,created_at)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT (buyer_user_id,form_id) DO NOTHING`,
		req.BuyerUserID, req.FormID, fingerprint[:], campaign.ID, req.Date); err != nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, fmt.Errorf("insert giveaway launch command: %w", err)
	}
	return campaign, cardSend, nil
}

// channelGiveawayByID загружает кампанию по id.
func (s *StarsPurchaseStore) channelGiveawayByID(ctx context.Context, id int64) (domain.ChannelGiveaway, error) {
	row, err := scanChannelGiveawayRow(func(dest ...any) error {
		return s.db.QueryRow(ctx, `SELECT `+channelGiveawayColumns+` FROM channel_giveaways WHERE id=$1`, id).Scan(dest...)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ChannelGiveaway{}, domain.ErrStarsPurchaseFormInvalid
	}
	if err != nil {
		return domain.ChannelGiveaway{}, fmt.Errorf("load channel giveaway by id: %w", err)
	}
	return row.domain()
}

// MarkPrepaidGiveawayCreditUsed связывает списанный слот с кампанией.
func (s *StarsPurchaseStore) MarkPrepaidGiveawayCreditUsed(ctx context.Context, creditID, campaignID int64) error {
	if s == nil || s.db == nil || creditID <= 0 || campaignID <= 0 {
		return domain.ErrStarsPurchaseFormInvalid
	}
	if _, err := s.db.Exec(ctx, `UPDATE prepaid_giveaway_credits
SET used_by_giveaway_id=$2 WHERE id=$1 AND used_at>0 AND used_by_giveaway_id=0`,
		creditID, campaignID); err != nil {
		return fmt.Errorf("mark prepaid giveaway credit used: %w", err)
	}
	return nil
}

// PrepaidGiveawayCredits возвращает неиспользованные предоплаченные слоты
// пользователя (premium.boostsStatus.prepaid_giveaways).
func (s *StarsPurchaseStore) PrepaidGiveawayCredits(ctx context.Context, userID int64) ([]domain.PrepaidGiveawayCredit, error) {
	if s == nil || s.db == nil || userID <= 0 {
		return nil, domain.ErrStarsPurchaseFormInvalid
	}
	rows, err := s.db.Query(ctx, `
SELECT id,user_id,kind,months,stars,quantity,created_at FROM prepaid_giveaway_credits
WHERE user_id=$1 AND used_at=0 ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list prepaid giveaway credits: %w", err)
	}
	defer rows.Close()
	var out []domain.PrepaidGiveawayCredit
	for rows.Next() {
		var credit domain.PrepaidGiveawayCredit
		var kind string
		if err := rows.Scan(&credit.ID, &credit.UserID, &kind, &credit.Months, &credit.Stars,
			&credit.Quantity, &credit.CreatedAt); err != nil {
			return nil, err
		}
		credit.Kind = domain.ChannelGiveawayKind(kind)
		out = append(out, credit)
	}
	return out, rows.Err()
}

// GrantPrepaidGiveawayCredit выдаёт пользователю предоплаченный слот розыгрыша.
func (s *StarsPurchaseStore) GrantPrepaidGiveawayCredit(ctx context.Context, credit domain.PrepaidGiveawayCredit) (domain.PrepaidGiveawayCredit, error) {
	if s == nil || s.db == nil || credit.UserID <= 0 || credit.Quantity <= 0 || credit.CreatedAt <= 0 || !credit.Kind.Valid() {
		return domain.PrepaidGiveawayCredit{}, domain.ErrStarsPurchaseFormInvalid
	}
	if (credit.Kind == domain.ChannelGiveawayKindPremium && (credit.Months <= 0 || credit.Stars != 0)) ||
		(credit.Kind == domain.ChannelGiveawayKindStars && (credit.Stars <= 0 || credit.Months != 0)) {
		return domain.PrepaidGiveawayCredit{}, domain.ErrStarsPurchaseFormInvalid
	}
	err := s.db.QueryRow(ctx, `
INSERT INTO prepaid_giveaway_credits (user_id,kind,months,stars,quantity,created_at)
VALUES($1,$2,$3,$4,$5,$6) RETURNING id`,
		credit.UserID, string(credit.Kind), credit.Months, credit.Stars, credit.Quantity,
		credit.CreatedAt).Scan(&credit.ID)
	if err != nil {
		return domain.PrepaidGiveawayCredit{}, fmt.Errorf("grant prepaid giveaway credit: %w", err)
	}
	return credit, nil
}

// ConsumePrepaidGiveawayCredit атомарно списывает слот в пользу кампании.
// Повторный запуск того же слота возвращает уже списанный слот (идемпотентность).
func (s *StarsPurchaseStore) ConsumePrepaidGiveawayCredit(ctx context.Context, userID, creditID, campaignID int64, now int) (domain.PrepaidGiveawayCredit, error) {
	if s == nil || s.db == nil || userID <= 0 || creditID <= 0 || now <= 0 {
		return domain.PrepaidGiveawayCredit{}, domain.ErrStarsPurchaseFormInvalid
	}
	var credit domain.PrepaidGiveawayCredit
	var kind string
	err := s.db.QueryRow(ctx, `
UPDATE prepaid_giveaway_credits SET used_at=$3, used_by_giveaway_id=$4
WHERE id=$1 AND user_id=$2 AND used_at=0
RETURNING id,user_id,kind,months,stars,quantity,created_at`,
		creditID, userID, now, campaignID).
		Scan(&credit.ID, &credit.UserID, &kind, &credit.Months, &credit.Stars, &credit.Quantity, &credit.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// Слот уже списан — отдаём его существующую запись, чтобы повторный
		// запрос запуска получил консистентный ответ.
		err = s.db.QueryRow(ctx, `
SELECT id,user_id,kind,months,stars,quantity,created_at FROM prepaid_giveaway_credits
WHERE id=$1 AND user_id=$2 AND used_at>0`, creditID, userID).
			Scan(&credit.ID, &credit.UserID, &kind, &credit.Months, &credit.Stars, &credit.Quantity, &credit.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PrepaidGiveawayCredit{}, domain.ErrStarsPurchaseFormInvalid
		}
	}
	if err != nil {
		return domain.PrepaidGiveawayCredit{}, fmt.Errorf("consume prepaid giveaway credit: %w", err)
	}
	credit.Kind = domain.ChannelGiveawayKind(kind)
	credit.Used = true
	return credit, nil
}

var (
	_ store.ChannelGiveawayStore = (*StarsPurchaseStore)(nil)
)
