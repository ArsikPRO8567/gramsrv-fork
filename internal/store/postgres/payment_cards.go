package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store/postgres/sqlcgen"
)

// PaymentCardsStore реализует рабочие реквизиты карт (админка) и сохранённые
// реквизиты пользователей. Оплата принимается ТОЛЬКО картой из
// payment_card_credentials; сохранённые реквизиты проверяются по тому же
// списку в момент оплаты.
type PaymentCardsStore struct {
	db sqlcgen.DBTX
}

// NewPaymentCardsStore создаёт store реквизитов на пуле/транзакции.
func NewPaymentCardsStore(db sqlcgen.DBTX) *PaymentCardsStore {
	return &PaymentCardsStore{db: db}
}

const paymentCardColumns = `id, label, card_number, expiry_month, expiry_year, cvc, enabled,
EXTRACT(epoch FROM created_at)::bigint, EXTRACT(epoch FROM updated_at)::bigint`

func scanPaymentCard(row pgx.Row) (domain.PaymentCardCredential, error) {
	var c domain.PaymentCardCredential
	var created, updated int64
	if err := row.Scan(&c.ID, &c.Label, &c.CardNumber, &c.ExpiryMonth, &c.ExpiryYear,
		&c.CVC, &c.Enabled, &created, &updated); err != nil {
		return domain.PaymentCardCredential{}, err
	}
	c.CreatedAt, c.UpdatedAt = int(created), int(updated)
	return c, nil
}

// ListCards возвращает все реквизиты (включая отключённые) в порядке создания.
func (s *PaymentCardsStore) ListCards(ctx context.Context) ([]domain.PaymentCardCredential, error) {
	rows, err := s.db.Query(ctx, `SELECT `+paymentCardColumns+` FROM payment_card_credentials ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list payment cards: %w", err)
	}
	defer rows.Close()
	out := make([]domain.PaymentCardCredential, 0, 8)
	for rows.Next() {
		c, scanErr := scanPaymentCard(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan payment card: %w", scanErr)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListEnabledCards возвращает только активные реквизиты — источник проверки оплат.
func (s *PaymentCardsStore) ListEnabledCards(ctx context.Context) ([]domain.PaymentCardCredential, error) {
	rows, err := s.db.Query(ctx, `SELECT `+paymentCardColumns+` FROM payment_card_credentials
WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list enabled payment cards: %w", err)
	}
	defer rows.Close()
	out := make([]domain.PaymentCardCredential, 0, 8)
	for rows.Next() {
		c, scanErr := scanPaymentCard(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan payment card: %w", scanErr)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpsertCard создаёт или обновляет реквизит по ExpectedVersion (оптимистично,
// как premium_plans). Номер нормализуется к цифрам.
func (s *PaymentCardsStore) UpsertCard(ctx context.Context, req domain.PaymentCardCredentialUpsertRequest) (domain.PaymentCardCredential, error) {
	number := domain.NormalizeCardNumber(req.CardNumber)
	if !domain.ValidCardNumber(number) {
		return domain.PaymentCardCredential{}, domain.ErrPaymentCardInvalid
	}
	if req.ExpiryMonth < 0 || req.ExpiryMonth > 12 || req.ExpiryYear < 0 || req.ExpiryYear > 2100 {
		return domain.PaymentCardCredential{}, domain.ErrPaymentCardInvalid
	}
	now := int(time.Now().Unix())
	if req.ID <= 0 {
		var id int64
		err := s.db.QueryRow(ctx, `INSERT INTO payment_card_credentials
(label, card_number, expiry_month, expiry_year, cvc, enabled, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,to_timestamp($7),to_timestamp($7))
ON CONFLICT (card_number) DO UPDATE SET
label=EXCLUDED.label, expiry_month=EXCLUDED.expiry_month, expiry_year=EXCLUDED.expiry_year,
cvc=EXCLUDED.cvc, enabled=EXCLUDED.enabled, updated_at=now()
RETURNING id`, req.Label, number, req.ExpiryMonth, req.ExpiryYear, req.CVC, req.Enabled, now).Scan(&id)
		if err != nil {
			return domain.PaymentCardCredential{}, fmt.Errorf("upsert payment card: %w", err)
		}
		return s.CardByID(ctx, id)
	}
	tag, err := s.db.Exec(ctx, `UPDATE payment_card_credentials SET
label=$2, card_number=$3, expiry_month=$4, expiry_year=$5, cvc=$6, enabled=$7, updated_at=now()
WHERE id=$1`, req.ID, req.Label, number, req.ExpiryMonth, req.ExpiryYear, req.CVC, req.Enabled)
	if err != nil {
		return domain.PaymentCardCredential{}, fmt.Errorf("update payment card: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.PaymentCardCredential{}, domain.ErrPaymentCardNotFound
	}
	return s.CardByID(ctx, req.ID)
}

// CardByID читает один реквизит.
func (s *PaymentCardsStore) CardByID(ctx context.Context, id int64) (domain.PaymentCardCredential, error) {
	c, err := scanPaymentCard(s.db.QueryRow(ctx, `SELECT `+paymentCardColumns+`
FROM payment_card_credentials WHERE id=$1`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PaymentCardCredential{}, domain.ErrPaymentCardNotFound
		}
		return domain.PaymentCardCredential{}, fmt.Errorf("get payment card: %w", err)
	}
	return c, nil
}

// DeleteCard удаляет реквизит. Возвращает true, если запись существовала.
func (s *PaymentCardsStore) DeleteCard(ctx context.Context, id int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM payment_card_credentials WHERE id=$1`, id)
	if err != nil {
		return false, fmt.Errorf("delete payment card: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ---- сохранённые реквизиты пользователя ----

// SaveCredential сохраняет реквизит пользователя (inputPaymentCredentials.save=true).
// Идентификатор генерируется сервером; title — маскированный номер.
func (s *PaymentCardsStore) SaveCredential(ctx context.Context, userID int64, credentialID, title, cardNumber string, date int) (domain.SavedPaymentCredential, error) {
	if userID <= 0 || credentialID == "" {
		return domain.SavedPaymentCredential{}, domain.ErrPaymentCardInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO saved_payment_credentials
(user_id, credential_id, title, card_number, created_at)
VALUES ($1,$2,$3,$4,to_timestamp($5))
ON CONFLICT (user_id, credential_id) DO UPDATE SET title=EXCLUDED.title, card_number=EXCLUDED.card_number`,
		userID, credentialID, title, domain.NormalizeCardNumber(cardNumber), date)
	if err != nil {
		return domain.SavedPaymentCredential{}, fmt.Errorf("save payment credential: %w", err)
	}
	return domain.SavedPaymentCredential{
		UserID: userID, CredentialID: credentialID, Title: title,
		CardNumber: domain.NormalizeCardNumber(cardNumber), CreatedAt: date,
	}, nil
}

// ListSavedCredentials возвращает сохранённые реквизиты пользователя
// (payments.getSavedInfo).
func (s *PaymentCardsStore) ListSavedCredentials(ctx context.Context, userID int64) ([]domain.SavedPaymentCredential, error) {
	rows, err := s.db.Query(ctx, `SELECT user_id, credential_id, title, card_number,
EXTRACT(epoch FROM created_at)::bigint FROM saved_payment_credentials
WHERE user_id=$1 ORDER BY created_at, credential_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list saved credentials: %w", err)
	}
	defer rows.Close()
	out := make([]domain.SavedPaymentCredential, 0, 4)
	for rows.Next() {
		var c domain.SavedPaymentCredential
		var created int64
		if err := rows.Scan(&c.UserID, &c.CredentialID, &c.Title, &c.CardNumber, &created); err != nil {
			return nil, fmt.Errorf("scan saved credential: %w", err)
		}
		c.CreatedAt = int(created)
		out = append(out, c)
	}
	return out, rows.Err()
}

// SavedCredential читает один сохранённый реквизит пользователя.
func (s *PaymentCardsStore) SavedCredential(ctx context.Context, userID int64, credentialID string) (domain.SavedPaymentCredential, bool, error) {
	var c domain.SavedPaymentCredential
	var created int64
	err := s.db.QueryRow(ctx, `SELECT user_id, credential_id, title, card_number,
EXTRACT(epoch FROM created_at)::bigint FROM saved_payment_credentials
WHERE user_id=$1 AND credential_id=$2`, userID, credentialID).
		Scan(&c.UserID, &c.CredentialID, &c.Title, &c.CardNumber, &created)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.SavedPaymentCredential{}, false, nil
		}
		return domain.SavedPaymentCredential{}, false, fmt.Errorf("get saved credential: %w", err)
	}
	c.CreatedAt = int(created)
	return c, true, nil
}

// DeleteSavedCredentials удаляет сохранённые реквизиты пользователя
// (payments.clearSavedInfo). cardsOnly — только карты.
func (s *PaymentCardsStore) DeleteSavedCredentials(ctx context.Context, userID int64) error {
	_, err := s.db.Exec(ctx, `DELETE FROM saved_payment_credentials WHERE user_id=$1`, userID)
	if err != nil {
		return fmt.Errorf("clear saved credentials: %w", err)
	}
	return nil
}

// ---- звёздные варианты покупки ----

const starsOptionColumns = `kind, stars, currency, amount, yearly_boosts, winners_json, enabled,
sort_order, version, EXTRACT(epoch FROM updated_at)::bigint`

// StarsPurchaseOptions возвращает настроенные варианты покупки звёзд
// (включая отключённые — для админки). Пустая таблица = настройки нет,
// RPC отдаёт встроенные значения по умолчанию.
func (s *PaymentCardsStore) StarsPurchaseOptions(ctx context.Context) ([]domain.StarsPurchaseOption, error) {
	rows, err := s.db.Query(ctx, `SELECT `+starsOptionColumns+` FROM stars_purchase_options
ORDER BY sort_order, stars, currency`)
	if err != nil {
		return nil, fmt.Errorf("list stars purchase options: %w", err)
	}
	defer rows.Close()
	out := make([]domain.StarsPurchaseOption, 0, 8)
	for rows.Next() {
		var o domain.StarsPurchaseOption
		var winners []byte
		var updated int64
		if err := rows.Scan(&o.Kind, &o.Stars, &o.Currency, &o.Amount, &o.YearlyBoosts,
			&winners, &o.Enabled, &o.SortOrder, &o.Version, &updated); err != nil {
			return nil, fmt.Errorf("scan stars purchase option: %w", err)
		}
		if len(winners) > 0 {
			decoded, decErr := decodeStarsWinnersJSON(winners)
			if decErr != nil {
				return nil, decErr
			}
			o.Winners = decoded
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertStarsPurchaseOption записывает один вариант (версия обновляется).
func (s *PaymentCardsStore) UpsertStarsPurchaseOption(ctx context.Context, req domain.StarsPurchaseOptionUpsertRequest) (domain.StarsPurchaseOption, error) {
	opt := domain.StarsPurchaseOption{
		Kind: req.Kind, Stars: req.Stars, Currency: req.Currency, Amount: req.Amount,
		YearlyBoosts: req.YearlyBoosts, Winners: req.Winners, Enabled: req.Enabled,
		SortOrder: req.SortOrder,
	}
	if !opt.Valid() {
		return domain.StarsPurchaseOption{}, domain.ErrStarsOptionInvalid
	}
	winners, err := encodeStarsWinnersJSON(req.Winners)
	if err != nil {
		return domain.StarsPurchaseOption{}, err
	}
	var version int64
	err = s.db.QueryRow(ctx, `INSERT INTO stars_purchase_options
(kind, stars, currency, amount, yearly_boosts, winners_json, enabled, sort_order, version, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,now())
ON CONFLICT (kind, stars, currency) DO UPDATE SET
amount=EXCLUDED.amount, yearly_boosts=EXCLUDED.yearly_boosts, winners_json=EXCLUDED.winners_json,
enabled=EXCLUDED.enabled, sort_order=EXCLUDED.sort_order, version=stars_purchase_options.version+1,
updated_at=now()
RETURNING version`, req.Kind, req.Stars, req.Currency, req.Amount, req.YearlyBoosts,
		winners, req.Enabled, req.SortOrder).Scan(&version)
	if err != nil {
		return domain.StarsPurchaseOption{}, fmt.Errorf("upsert stars purchase option: %w", err)
	}
	opt.Version = version
	return opt, nil
}

// DeleteStarsPurchaseOption удаляет вариант (возврат к встроенному значению).
func (s *PaymentCardsStore) DeleteStarsPurchaseOption(ctx context.Context, kind domain.StarsPurchaseOptionKind, stars int64, currency string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM stars_purchase_options
WHERE kind=$1 AND stars=$2 AND currency=$3`, kind, stars, currency)
	if err != nil {
		return false, fmt.Errorf("delete stars purchase option: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}
