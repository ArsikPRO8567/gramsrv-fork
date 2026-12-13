package promo

import (
	"context"
	"strings"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// SMSJobsReader — доступность и состояние участия в peer-to-peer login
// program. Достаточно narrow-подмножества store.SMSJobsStore (миграции
// 0216/0217): флаг users.smsjobs_available и строка user_sms_jobs.
type SMSJobsReader interface {
	Eligible(ctx context.Context, userID int64) (bool, error)
	State(ctx context.Context, userID int64) (*domain.UserSMSJobs, bool, error)
}

// Service — раунд 66: suggestions (уведомления вверху чатов,
// help.getPromoData). Документация: https://corefork.telegram.org/api/config#suggestions.
//
// На один ответ собирает:
//   - кастомное уведомление из админки (вкладка «Рассылки») — для всех
//     пользователей, пока не закрыто этим пользователем;
//   - базовую подсказку PREMIUM_SMSJOBS — пользователям с доступом к
//     peer-to-peer login program, ещё не подключившим её;
//   - список закрытий (dismissed_suggestions) — нужен клиентам для inverted
//     suggestions и для устойчивости «закрыл — не показываем».
type Service struct {
	store   store.SuggestionsStore
	smsJobs SMSJobsReader
}

// New создаёт promo-сервис. store обязателен; smsJobs может отсутствовать —
// тогда подсказка PREMIUM_SMSJOBS не публикуется.
func New(store store.SuggestionsStore, smsJobs SMSJobsReader) *Service {
	return &Service{store: store, smsJobs: smsJobs}
}

// Suggestions собирает снимок подсказок пользователя (help.getPromoData).
// now — текущее unix-время автора запроса (задаёт expires).
func (s *Service) Suggestions(ctx context.Context, userID int64, now int) (domain.PromoSuggestions, error) {
	out := domain.PromoSuggestions{
		Expires:              now + domain.PromoDataTTL,
		PendingSuggestions:   []string{},
		DismissedSuggestions: []string{},
	}
	if s == nil || s.store == nil || userID <= 0 {
		return out, nil
	}
	dismissed, err := s.store.DismissedSuggestions(ctx, userID)
	if err != nil {
		return domain.PromoSuggestions{}, err
	}
	out.DismissedSuggestions = append([]string(nil), dismissed...)
	dismissedSet := make(map[string]struct{}, len(dismissed))
	for _, suggestion := range dismissed {
		dismissedSet[suggestion] = struct{}{}
	}
	if _, closed := dismissedSet[domain.SuggestionPremiumSMSJobs]; !closed {
		pending, err := s.pendingPremiumSMSJobs(ctx, userID)
		if err != nil {
			return domain.PromoSuggestions{}, err
		}
		if pending {
			out.PendingSuggestions = append(out.PendingSuggestions, domain.SuggestionPremiumSMSJobs)
		}
	}
	custom, found, err := s.store.CustomSuggestion(ctx)
	if err != nil {
		return domain.PromoSuggestions{}, err
	}
	if found && custom != nil && custom.Enabled && custom.Suggestion != "" {
		if _, closed := dismissedSet[custom.Suggestion]; !closed {
			snapshot := *custom
			out.Custom = &snapshot
		}
	}
	return out, nil
}

// pendingPremiumSMSJobs сообщает, показывать ли приглашение peer-to-peer
// login program: доступ выдан (users.smsjobs_available) и программа ещё не
// подключена (нет активного участия user_sms_jobs.joined). Отключившийся
// участник уже закрыл подсказку при подключении (клиент шлёт
// dismissSuggestion), поэтому повторно не приглашается.
func (s *Service) pendingPremiumSMSJobs(ctx context.Context, userID int64) (bool, error) {
	if s.smsJobs == nil {
		return false, nil
	}
	eligible, err := s.smsJobs.Eligible(ctx, userID)
	if err != nil || !eligible {
		return false, err
	}
	state, found, err := s.smsJobs.State(ctx, userID)
	if err != nil {
		return false, err
	}
	if found && state.Joined {
		return false, nil
	}
	return true, nil
}

// Dismiss закрывает подсказку для пользователя (help.dismissSuggestion,
// peer=inputPeerEmpty для базовых и кастомных подсказок). Пустой или
// слишком длинный идентификатор игнорируется — ответ остаётся идемпотентным
// BoolTrue (клиенты не ретраят его).
func (s *Service) Dismiss(ctx context.Context, userID int64, suggestion string) error {
	if s == nil || s.store == nil || userID <= 0 {
		return nil
	}
	suggestion = strings.TrimSpace(suggestion)
	if suggestion == "" || len(suggestion) > domain.MaxSuggestionIDLength {
		return nil
	}
	return s.store.DismissSuggestion(ctx, userID, suggestion)
}
