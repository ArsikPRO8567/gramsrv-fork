package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"telesrv/internal/domain"
)

// CustomSuggestionStore — раунд 66: сохранение кастомного уведомления
// (suggestions, help.getPromoData, миграция 0218) и снятие закрытий
// подсказок. Опциональный деп: без него команда SetCustomSuggestion
// отвечает ошибкой конфигурации.
type CustomSuggestionStore interface {
	// CustomSuggestion читает активное кастомное уведомление (для
	// dry-run/details). Отсутствие строки — (nil, false, nil).
	CustomSuggestion(ctx context.Context) (*domain.CustomSuggestion, bool, error)
	// UpsertCustomSuggestion сохраняет кастомное уведомление.
	UpsertCustomSuggestion(ctx context.Context, s domain.CustomSuggestion) error
	// ClearSuggestionDismissal снимает закрытие подсказки пользователя.
	ClearSuggestionDismissal(ctx context.Context, userID int64, suggestion string) error
}

// ActionSetCustomSuggestion — раунд 66: публикация кастомного уведомления
// всем пользователям (вкладка «Рассылки» админки → баннер вверху чатов).
const ActionSetCustomSuggestion = "suggestions.set_custom"

// SetCustomSuggestionRequest — публикация/обновление кастомного уведомления
// (help.pendingSuggestion#e7e82e12: title/description/url). Enabled=false
// убирает баннер, сохраняя текст для редактирования.
type SetCustomSuggestionRequest struct {
	CommandMeta
	Enabled     bool   `json:"enabled"`
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

// SetCustomSuggestion публикует кастомное уведомление всем пользователям.
// Каждая подтверждённая публикация генерирует новый идентификатор
// suggestion (custom_<hex>), поэтому баннер появляется у всех заново — даже
// у тех, кто закрыл прежнюю подсказку (закрытие привязано к идентификатору).
func (s *Service) SetCustomSuggestion(ctx context.Context, req SetCustomSuggestionRequest) (CommandResult, error) {
	if s == nil || s.customSuggestions == nil {
		return CommandResult{}, fmt.Errorf("admin suggestions dependency is not configured")
	}
	title := strings.TrimSpace(req.Title)
	description := strings.TrimSpace(req.Description)
	url := strings.TrimSpace(req.URL)
	if req.Enabled && title == "" {
		return CommandResult{}, fmt.Errorf("title is required for an enabled suggestion")
	}
	if len(title) > domain.MaxCustomSuggestionTitle {
		return CommandResult{}, fmt.Errorf("title exceeds %d bytes", domain.MaxCustomSuggestionTitle)
	}
	if len(description) > domain.MaxCustomSuggestionDescription {
		return CommandResult{}, fmt.Errorf("description exceeds %d bytes", domain.MaxCustomSuggestionDescription)
	}
	if len(url) > domain.MaxCustomSuggestionURL {
		return CommandResult{}, fmt.Errorf("url exceeds %d bytes", domain.MaxCustomSuggestionURL)
	}
	return s.runCommand(ctx, req.CommandMeta, ActionSetCustomSuggestion, 0, domain.Peer{}, req, func() (CommandResult, error) {
		previous, found, err := s.customSuggestions.CustomSuggestion(ctx)
		if err != nil {
			return CommandResult{}, err
		}
		previousID := ""
		if found && previous != nil {
			previousID = previous.Suggestion
		}
		// Новый идентификатор на каждую публикацию: клиенты показывают
		// подсказку по (suggestion, не закрыт пользователем), так что
		// смена id делает баннер видимым всем, включая закрывших прежний.
		suggestionID := previousID
		if req.Enabled {
			suggestionID, err = newCustomSuggestionID()
			if err != nil {
				return CommandResult{}, err
			}
		}
		details := map[string]any{
			"previous_suggestion": previousID,
			"new_suggestion":      suggestionID,
			"enabled":             req.Enabled,
		}
		if req.DryRun {
			details["would_change"] = !found || previousID != suggestionID ||
				previous.Title != title || previous.Description != description || previous.URL != url
			return CommandResult{Message: "dry-run completed", Details: details}, nil
		}
		if err := s.customSuggestions.UpsertCustomSuggestion(ctx, domain.CustomSuggestion{
			Suggestion:  suggestionID,
			Title:       title,
			Description: description,
			URL:         url,
			Enabled:     req.Enabled,
			UpdatedAt:   int(time.Now().Unix()),
		}); err != nil {
			return CommandResult{}, err
		}
		return CommandResult{Message: "custom suggestion updated", Details: details}, nil
	})
}

// newCustomSuggestionID генерирует публичный идентификатор кастомного
// уведомления (custom_ + 12 hex; ≤ 64 символов, миграция 0218).
func newCustomSuggestionID() (string, error) {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate custom suggestion id: %w", err)
	}
	return domain.SuggestionCustomPrefix + hex.EncodeToString(buf[:]), nil
}
