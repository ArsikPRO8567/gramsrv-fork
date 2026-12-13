package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"telesrv/internal/domain"
)

// PromoSuggestionStore — раунд 66: suggestions (уведомления вверху чатов,
// help.getPromoData), память. Повторяет поведение postgres.PromoSuggestionStore
// для тестов: синглтон кастомного уведомления из админки и закрытия подсказок
// пользователями (миграция 0218).
type PromoSuggestionStore struct {
	mu sync.RWMutex

	custom     *domain.CustomSuggestion
	customSet  bool
	dismissals map[int64]map[string]time.Time
}

// NewPromoSuggestionStore создаёт память-реализацию store.SuggestionsStore.
func NewPromoSuggestionStore() *PromoSuggestionStore {
	return &PromoSuggestionStore{dismissals: make(map[int64]map[string]time.Time)}
}

// CustomSuggestion читает активное кастомное уведомление.
func (s *PromoSuggestionStore) CustomSuggestion(_ context.Context) (*domain.CustomSuggestion, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.customSet {
		return nil, false, nil
	}
	return cloneCustomSuggestion(s.custom), true, nil
}

// UpsertCustomSuggestion сохраняет кастомное уведомление.
func (s *PromoSuggestionStore) UpsertCustomSuggestion(_ context.Context, suggestion domain.CustomSuggestion) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := suggestion
	if stored.UpdatedAt == 0 {
		stored.UpdatedAt = int(time.Now().Unix())
	}
	s.custom = &stored
	s.customSet = true
	return nil
}

// DismissedSuggestions возвращает все закрытия подсказок пользователя.
func (s *PromoSuggestionStore) DismissedSuggestions(_ context.Context, userID int64) ([]string, error) {
	if s == nil || userID <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	perUser := s.dismissals[userID]
	out := make([]string, 0, len(perUser))
	for suggestion := range perUser {
		out = append(out, suggestion)
	}
	sort.Strings(out)
	return out, nil
}

// DismissSuggestion закрывает подсказку для пользователя (идемпотентно).
func (s *PromoSuggestionStore) DismissSuggestion(_ context.Context, userID int64, suggestion string) error {
	if s == nil || userID <= 0 || suggestion == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	perUser := s.dismissals[userID]
	if perUser == nil {
		perUser = make(map[string]time.Time)
		s.dismissals[userID] = perUser
	}
	if _, exists := perUser[suggestion]; !exists {
		perUser[suggestion] = time.Now()
	}
	return nil
}

// ClearSuggestionDismissal снимает закрытие подсказки для пользователя.
func (s *PromoSuggestionStore) ClearSuggestionDismissal(_ context.Context, userID int64, suggestion string) error {
	if s == nil || userID <= 0 || suggestion == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if perUser := s.dismissals[userID]; perUser != nil {
		delete(perUser, suggestion)
	}
	return nil
}

func cloneCustomSuggestion(s *domain.CustomSuggestion) *domain.CustomSuggestion {
	if s == nil {
		return nil
	}
	clone := *s
	return &clone
}
