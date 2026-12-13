package admin

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// Раунд 66: кастомное уведомление (suggestions, help.getPromoData,
// миграция 0218) и снятие закрытия PREMIUM_SMSJOBS при выдаче доступа к
// peer-to-peer login program.

type fakeSuggestionsStore struct {
	upserts   []domain.CustomSuggestion
	upsertErr error
	cleared   []clearedDismissal
	custom    *domain.CustomSuggestion
	customSet bool
}

type clearedDismissal struct {
	userID     int64
	suggestion string
}

func (f *fakeSuggestionsStore) CustomSuggestion(context.Context) (*domain.CustomSuggestion, bool, error) {
	if !f.customSet {
		return nil, false, nil
	}
	return f.custom, true, nil
}

func (f *fakeSuggestionsStore) UpsertCustomSuggestion(_ context.Context, s domain.CustomSuggestion) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	stored := s
	f.custom = &stored
	f.customSet = true
	f.upserts = append(f.upserts, stored)
	return nil
}

func (f *fakeSuggestionsStore) DismissedSuggestions(context.Context, int64) ([]string, error) {
	return nil, nil
}

func (f *fakeSuggestionsStore) DismissSuggestion(context.Context, int64, string) error { return nil }

func (f *fakeSuggestionsStore) ClearSuggestionDismissal(_ context.Context, userID int64, suggestion string) error {
	f.cleared = append(f.cleared, clearedDismissal{userID: userID, suggestion: suggestion})
	return nil
}

func TestSetCustomSuggestionPublishDisableAndValidation(t *testing.T) {
	ctx := context.Background()
	store := &fakeSuggestionsStore{}
	svc := NewService(Dependencies{
		Commands:          newMemoryCommandRepo(),
		Users:             &fakeUsersService{},
		CustomSuggestions: store,
		Now:               fixedNow,
	})

	// Включённое уведомление без заголовка — ошибка валидации.
	if _, err := svc.SetCustomSuggestion(ctx, SetCustomSuggestionRequest{
		CommandMeta: CommandMeta{CommandID: "sug-1", Actor: "ops", Reason: "publish"},
		Enabled:     true,
	}); err == nil {
		t.Fatalf("enabled without title: want error")
	}

	// Публикация: новый идентификатор custom_…, стор получил включённую строку.
	result, err := svc.SetCustomSuggestion(ctx, SetCustomSuggestionRequest{
		CommandMeta: CommandMeta{CommandID: "sug-2", Actor: "ops", Reason: "publish"},
		Enabled:     true,
		Title:       "  Новости платформы  ",
		Description: "Читайте канал",
		URL:         " https://example.org/news ",
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	newID, _ := result.Details["new_suggestion"].(string)
	if len(store.upserts) != 1 || !store.upserts[0].Enabled ||
		store.upserts[0].Title != "Новости платформы" ||
		store.upserts[0].URL != "https://example.org/news" ||
		len(newID) == 0 || len(newID) > domain.MaxSuggestionIDLength ||
		newID[:len(domain.SuggestionCustomPrefix)] != domain.SuggestionCustomPrefix {
		t.Fatalf("upsert = %+v, new_suggestion = %q, want trimmed enabled custom_ id", store.upserts, newID)
	}

	// Отключение: текст сохраняется, баннер выключается, идентификатор прежний.
	if _, err := svc.SetCustomSuggestion(ctx, SetCustomSuggestionRequest{
		CommandMeta: CommandMeta{CommandID: "sug-3", Actor: "ops", Reason: "disable"},
		Enabled:     false,
		Title:       "Новости платформы",
	}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if len(store.upserts) != 2 || store.upserts[1].Enabled || store.upserts[1].Suggestion != newID {
		t.Fatalf("disable upsert = %+v, want disabled with same id %q", store.upserts, newID)
	}

	// Dry-run не пишет в стор.
	dry, err := svc.SetCustomSuggestion(ctx, SetCustomSuggestionRequest{
		CommandMeta: CommandMeta{CommandID: "dry-sug", Actor: "ops", Reason: "check", DryRun: true},
		Enabled:     true,
		Title:       "Проба",
	})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if !dry.DryRun || len(store.upserts) != 2 {
		t.Fatalf("dry-run result = %+v, upserts = %d, want no store write", dry, len(store.upserts))
	}
	if _, ok := dry.Details["would_change"]; !ok {
		t.Fatalf("dry-run details = %+v, want would_change", dry.Details)
	}
}

func TestSetSMSJobsAvailableClearsPremiumSMSJobsDismissal(t *testing.T) {
	ctx := context.Background()
	store := &fakeSuggestionsStore{}
	users := &fakeUsersService{users: map[int64]domain.User{1001: {ID: 1001}}}
	svc := NewService(Dependencies{
		Commands:          newMemoryCommandRepo(),
		Users:             users,
		CustomSuggestions: store,
		Now:               fixedNow,
	})

	// Выдача доступа снимает закрытие подсказки PREMIUM_SMSJOBS.
	if _, err := svc.SetSMSJobsAvailable(ctx, SetSMSJobsAvailableRequest{
		CommandMeta: CommandMeta{CommandID: "smsjobs-1", Actor: "ops", Reason: "grant"},
		UserID:      1001,
		SMSJobs:     true,
	}); err != nil {
		t.Fatalf("grant smsjobs: %v", err)
	}
	if len(store.cleared) != 1 || store.cleared[0].userID != 1001 ||
		store.cleared[0].suggestion != domain.SuggestionPremiumSMSJobs {
		t.Fatalf("cleared = %+v, want PREMIUM_SMSJOBS for 1001", store.cleared)
	}

	// Снятие доступа закрытие не трогает.
	if _, err := svc.SetSMSJobsAvailable(ctx, SetSMSJobsAvailableRequest{
		CommandMeta: CommandMeta{CommandID: "smsjobs-2", Actor: "ops", Reason: "revoke"},
		UserID:      1001,
		SMSJobs:     false,
	}); err != nil {
		t.Fatalf("revoke smsjobs: %v", err)
	}
	if len(store.cleared) != 1 {
		t.Fatalf("cleared after revoke = %+v, want unchanged", store.cleared)
	}

	// Без suggestions-депа выдача доступа по-прежнему работает.
	svcNoSuggestions := NewService(Dependencies{
		Commands: newMemoryCommandRepo(),
		Users:    users,
		Now:      fixedNow,
	})
	if _, err := svcNoSuggestions.SetSMSJobsAvailable(ctx, SetSMSJobsAvailableRequest{
		CommandMeta: CommandMeta{CommandID: "smsjobs-3", Actor: "ops", Reason: "grant"},
		UserID:      1001,
		SMSJobs:     true,
	}); err != nil {
		t.Fatalf("grant without suggestions dep: %v", err)
	}

	// Команда SetCustomSuggestion без депа — ошибка конфигурации.
	if _, err := svcNoSuggestions.SetCustomSuggestion(ctx, SetCustomSuggestionRequest{
		CommandMeta: CommandMeta{CommandID: "sug-4", Actor: "ops", Reason: "publish"},
		Enabled:     true,
		Title:       "T",
	}); err == nil {
		t.Fatalf("set custom without dep: want error")
	}
	_ = time.Now
}
