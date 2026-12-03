package main

// Раунд 56: чтение рабочих реквизитов карт и вариантов покупки звёзд
// для блока «Звёзды и Premium» админ-панели (только SELECT).

import (
	"context"
	"encoding/json"
	"fmt"

	"telesrv/internal/domain"
)

// jsonUnmarshalInto — маленькая обёртка, чтобы не тянуть json-импорт в callers.
func jsonUnmarshalInto(data []byte, target any) error {
	return json.Unmarshal(data, target)
}

// PaymentCardRow — рабочий реквизит для таблицы админ-панели.
type PaymentCardRow = domain.PaymentCardCredential

// ListPaymentCards возвращает все реквизиты (включая отключённые).
func (s *readStore) ListPaymentCards(ctx context.Context) ([]PaymentCardRow, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, label, card_number, expiry_month, expiry_year, COALESCE(cvc, ''), enabled,
	EXTRACT(epoch FROM created_at)::bigint, EXTRACT(epoch FROM updated_at)::bigint
FROM payment_card_credentials
ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list payment cards: %w", err)
	}
	defer rows.Close()
	out := make([]PaymentCardRow, 0, 8)
	for rows.Next() {
		var card domain.PaymentCardCredential
		var created, updated int64
		if err := rows.Scan(&card.ID, &card.Label, &card.CardNumber, &card.ExpiryMonth, &card.ExpiryYear,
			&card.CVC, &card.Enabled, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan payment card: %w", err)
		}
		card.CreatedAt, card.UpdatedAt = int(created), int(updated)
		out = append(out, card)
	}
	return out, rows.Err()
}

// ListStarsPurchaseOptions возвращает настроенные варианты покупки звёзд.
func (s *readStore) ListStarsPurchaseOptions(ctx context.Context) ([]domain.StarsPurchaseOption, error) {
	rows, err := s.pool.Query(ctx, `
SELECT kind, stars, currency, amount, yearly_boosts, winners_json, enabled, sort_order, version,
	EXTRACT(epoch FROM updated_at)::bigint
FROM stars_purchase_options
ORDER BY sort_order, stars, currency`)
	if err != nil {
		return nil, fmt.Errorf("list stars purchase options: %w", err)
	}
	defer rows.Close()
	out := make([]domain.StarsPurchaseOption, 0, 8)
	for rows.Next() {
		var option domain.StarsPurchaseOption
		var winners []byte
		var updated int64
		if err := rows.Scan(&option.Kind, &option.Stars, &option.Currency, &option.Amount,
			&option.YearlyBoosts, &winners, &option.Enabled, &option.SortOrder, &option.Version, &updated); err != nil {
			return nil, fmt.Errorf("scan stars purchase option: %w", err)
		}
		if len(winners) > 0 {
			_ = jsonUnmarshalInto(winners, &option.Winners)
		}
		out = append(out, option)
	}
	return out, rows.Err()
}
