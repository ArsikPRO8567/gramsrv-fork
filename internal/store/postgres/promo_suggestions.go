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

// PromoSuggestionStore — раунд 66: suggestions (уведомления вверху чатов,
// help.getPromoData), PostgreSQL. Таблицы promo_custom_suggestion
// (синглтон кастомного уведомления из админки) и promo_suggestion_dismissals
// (закрытия подсказок, миграция 0218).
type PromoSuggestionStore struct {
	db sqlcgen.DBTX
}

// NewPromoSuggestionStore создаёт PromoSuggestionStore на pgx-пуле или
// транзакции.
func NewPromoSuggestionStore(db sqlcgen.DBTX) *PromoSuggestionStore {
	return &PromoSuggestionStore{db: db}
}

const promoCustomSuggestionColumns = `suggestion, title, description, url, enabled, EXTRACT(EPOCH FROM updated_at)::int`

func scanPromoCustomSuggestion(row pgx.Row) (*domain.CustomSuggestion, error) {
	var s domain.CustomSuggestion
	err := row.Scan(&s.Suggestion, &s.Title, &s.Description, &s.URL, &s.Enabled, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// CustomSuggestion читает активное кастомное уведомление. Строка отсутствует
// (миграция не применена или первая публикация ещё не выполнена) —
// (nil, false, nil).
func (s *PromoSuggestionStore) CustomSuggestion(ctx context.Context) (*domain.CustomSuggestion, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	suggestion, err := scanPromoCustomSuggestion(s.db.QueryRow(ctx,
		`SELECT `+promoCustomSuggestionColumns+` FROM promo_custom_suggestion WHERE id = 1`))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read promo custom suggestion: %w", err)
	}
	return suggestion, true, nil
}

// UpsertCustomSuggestion сохраняет кастомное уведомление (включая
// выключенное). updated_at проставляется на сервере БД.
func (s *PromoSuggestionStore) UpsertCustomSuggestion(ctx context.Context, suggestion domain.CustomSuggestion) error {
	if s == nil {
		return fmt.Errorf("promo suggestion store is not configured")
	}
	updatedAt := time.Unix(int64(suggestion.UpdatedAt), 0)
	_, err := s.db.Exec(ctx,
		`INSERT INTO promo_custom_suggestion (id, enabled, suggestion, title, description, url, updated_at)
                 VALUES (1, $1, $2, $3, $4, $5, $6)
                 ON CONFLICT (id) DO UPDATE SET
                     enabled = EXCLUDED.enabled,
                     suggestion = EXCLUDED.suggestion,
                     title = EXCLUDED.title,
                     description = EXCLUDED.description,
                     url = EXCLUDED.url,
                     updated_at = EXCLUDED.updated_at`,
		suggestion.Enabled, suggestion.Suggestion, suggestion.Title,
		suggestion.Description, suggestion.URL, updatedAt)
	if err != nil {
		return fmt.Errorf("upsert promo custom suggestion: %w", err)
	}
	return nil
}

// DismissedSuggestions возвращает все закрытия подсказок пользователя.
func (s *PromoSuggestionStore) DismissedSuggestions(ctx context.Context, userID int64) ([]string, error) {
	if s == nil || userID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT suggestion FROM promo_suggestion_dismissals WHERE user_id = $1 ORDER BY suggestion`, userID)
	if err != nil {
		return nil, fmt.Errorf("list promo suggestion dismissals: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0, 8)
	for rows.Next() {
		var suggestion string
		if err := rows.Scan(&suggestion); err != nil {
			return nil, fmt.Errorf("scan promo suggestion dismissal: %w", err)
		}
		out = append(out, suggestion)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate promo suggestion dismissals: %w", err)
	}
	return out, nil
}

// DismissSuggestion закрывает подсказку для пользователя (идемпотентно).
func (s *PromoSuggestionStore) DismissSuggestion(ctx context.Context, userID int64, suggestion string) error {
	if s == nil || userID <= 0 || suggestion == "" {
		return nil
	}
	_, err := s.db.Exec(ctx,
		`INSERT INTO promo_suggestion_dismissals (user_id, suggestion, dismissed_at)
                 VALUES ($1, $2, now())
                 ON CONFLICT (user_id, suggestion) DO NOTHING`,
		userID, suggestion)
	if err != nil {
		return fmt.Errorf("dismiss promo suggestion: %w", err)
	}
	return nil
}

// ClearSuggestionDismissal снимает закрытие подсказки для пользователя.
func (s *PromoSuggestionStore) ClearSuggestionDismissal(ctx context.Context, userID int64, suggestion string) error {
	if s == nil || userID <= 0 || suggestion == "" {
		return nil
	}
	_, err := s.db.Exec(ctx,
		`DELETE FROM promo_suggestion_dismissals WHERE user_id = $1 AND suggestion = $2`,
		userID, suggestion)
	if err != nil {
		return fmt.Errorf("clear promo suggestion dismissal: %w", err)
	}
	return nil
}
