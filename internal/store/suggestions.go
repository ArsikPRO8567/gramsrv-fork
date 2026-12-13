package store

import (
	"context"

	"telesrv/internal/domain"
)

// SuggestionsStore — раунд 66: suggestions (уведомления вверху чатов,
// help.getPromoData), миграция 0218. Активное кастомное уведомление
// (promo_custom_suggestion, синглтон) и закрытия подсказок пользователями
// (promo_suggestion_dismissals). Реализации: postgres (прод), memory (тесты).
type SuggestionsStore interface {
	// CustomSuggestion читает активное кастомное уведомление
	// (promo_custom_suggestion). Строка отсутствует — (nil, false, nil).
	CustomSuggestion(ctx context.Context) (*domain.CustomSuggestion, bool, error)
	// UpsertCustomSuggestion сохраняет кастомное уведомление (включая
	// выключенное — текст остаётся в админке, баннер не отдаётся). Идентификатор
	// suggestion задаёт вызывающий (новый на каждую публикацию).
	UpsertCustomSuggestion(ctx context.Context, s domain.CustomSuggestion) error
	// DismissedSuggestions возвращает идентификаторы всех подсказок,
	// закрытых пользователем (help.dismissSuggestion).
	DismissedSuggestions(ctx context.Context, userID int64) ([]string, error)
	// DismissSuggestion закрывает подсказку для пользователя; повторное
	// закрытие — идемпотентный upsert.
	DismissSuggestion(ctx context.Context, userID int64, suggestion string) error
	// ClearSuggestionDismissal снимает закрытие подсказки для пользователя
	// (повторная публикация уведомления или пере-выдача доступа в админке).
	ClearSuggestionDismissal(ctx context.Context, userID int64, suggestion string) error
}
