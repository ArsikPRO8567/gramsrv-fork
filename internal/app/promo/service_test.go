package promo

import (
	"context"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// Раунд 66: suggestions (уведомления вверху чатов, help.getPromoData) —
// сборка снимка по пользователю: кастомное уведомление из админки,
// подсказка PREMIUM_SMSJOBS и персистентные закрытия.

type fakeSMSJobs struct {
	eligible map[int64]bool
	joined   map[int64]bool
}

func newFakeSMSJobs() *fakeSMSJobs {
	return &fakeSMSJobs{eligible: map[int64]bool{}, joined: map[int64]bool{}}
}

func (f *fakeSMSJobs) Eligible(_ context.Context, userID int64) (bool, error) {
	return f.eligible[userID], nil
}

func (f *fakeSMSJobs) State(_ context.Context, userID int64) (*domain.UserSMSJobs, bool, error) {
	if !f.joined[userID] {
		return nil, false, nil
	}
	return &domain.UserSMSJobs{UserID: userID, Joined: true}, true, nil
}

func TestPromoSuggestionsEmptySnapshot(t *testing.T) {
	store := memory.NewPromoSuggestionStore()
	svc := New(store, nil)
	out, err := svc.Suggestions(context.Background(), 41, 1000)
	if err != nil {
		t.Fatalf("suggestions: %v", err)
	}
	if out.Expires != 1000+domain.PromoDataTTL {
		t.Fatalf("expires = %d, want %d", out.Expires, 1000+domain.PromoDataTTL)
	}
	if len(out.PendingSuggestions) != 0 || len(out.DismissedSuggestions) != 0 || out.Custom != nil {
		t.Fatalf("snapshot = %+v, want empty", out)
	}
}

func TestPromoSuggestionsCustomLifecycle(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPromoSuggestionStore()
	svc := New(store, nil)

	// Выключенное уведомление не отдаётся.
	if err := store.UpsertCustomSuggestion(ctx, domain.CustomSuggestion{
		Suggestion: "custom_abc", Title: "T", Description: "D", URL: "https://x", Enabled: false, UpdatedAt: 5,
	}); err != nil {
		t.Fatalf("upsert disabled: %v", err)
	}
	out, err := svc.Suggestions(ctx, 41, 1000)
	if err != nil {
		t.Fatalf("suggestions disabled: %v", err)
	}
	if out.Custom != nil {
		t.Fatalf("custom = %+v, want nil while disabled", out.Custom)
	}

	// Включённое — отдаётся со всеми полями.
	if err := store.UpsertCustomSuggestion(ctx, domain.CustomSuggestion{
		Suggestion: "custom_abc", Title: "T", Description: "D", URL: "https://x", Enabled: true, UpdatedAt: 6,
	}); err != nil {
		t.Fatalf("upsert enabled: %v", err)
	}
	out, err = svc.Suggestions(ctx, 41, 1000)
	if err != nil {
		t.Fatalf("suggestions enabled: %v", err)
	}
	if out.Custom == nil || out.Custom.Suggestion != "custom_abc" || out.Custom.Title != "T" ||
		out.Custom.Description != "D" || out.Custom.URL != "https://x" {
		t.Fatalf("custom = %+v, want enabled suggestion", out.Custom)
	}

	// Закрытие пользователем скрывает баннер и попадает в dismissed.
	if err := svc.Dismiss(ctx, 41, "custom_abc"); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	out, err = svc.Suggestions(ctx, 41, 1000)
	if err != nil {
		t.Fatalf("suggestions after dismiss: %v", err)
	}
	if out.Custom != nil {
		t.Fatalf("custom after dismiss = %+v, want nil", out.Custom)
	}
	if len(out.DismissedSuggestions) != 1 || out.DismissedSuggestions[0] != "custom_abc" {
		t.Fatalf("dismissed = %v, want [custom_abc]", out.DismissedSuggestions)
	}

	// Другому пользователю баннер по-прежнему виден.
	out, err = svc.Suggestions(ctx, 42, 1000)
	if err != nil {
		t.Fatalf("suggestions other user: %v", err)
	}
	if out.Custom == nil || out.Custom.Suggestion != "custom_abc" {
		t.Fatalf("custom for other user = %+v, want suggestion", out.Custom)
	}

	// Повторная публикация (новый идентификатор) снова видна закрывшему.
	if err := store.UpsertCustomSuggestion(ctx, domain.CustomSuggestion{
		Suggestion: "custom_def", Title: "T2", Enabled: true, UpdatedAt: 7,
	}); err != nil {
		t.Fatalf("republish: %v", err)
	}
	out, err = svc.Suggestions(ctx, 41, 1000)
	if err != nil {
		t.Fatalf("suggestions after republish: %v", err)
	}
	if out.Custom == nil || out.Custom.Suggestion != "custom_def" {
		t.Fatalf("custom after republish = %+v, want new suggestion", out.Custom)
	}
	if len(out.DismissedSuggestions) != 1 || out.DismissedSuggestions[0] != "custom_abc" {
		t.Fatalf("dismissed after republish = %v, want old id kept", out.DismissedSuggestions)
	}
}

func TestPromoSuggestionsPremiumSMSJobs(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPromoSuggestionStore()
	sms := newFakeSMSJobs()
	svc := New(store, sms)

	// Без доступа подсказки нет.
	out, err := svc.Suggestions(ctx, 7, 1000)
	if err != nil {
		t.Fatalf("suggestions: %v", err)
	}
	if len(out.PendingSuggestions) != 0 {
		t.Fatalf("pending = %v, want empty without access", out.PendingSuggestions)
	}

	// Доступ выдан (админка) — подсказка публикуется.
	sms.eligible[7] = true
	out, err = svc.Suggestions(ctx, 7, 1000)
	if err != nil {
		t.Fatalf("suggestions eligible: %v", err)
	}
	if len(out.PendingSuggestions) != 1 || out.PendingSuggestions[0] != domain.SuggestionPremiumSMSJobs {
		t.Fatalf("pending = %v, want [PREMIUM_SMSJOBS]", out.PendingSuggestions)
	}

	// Подключение программы убирает приглашение (клиент к этому моменту
	// закрывает подсказку и шлёт dismissSuggestion — проверяем оба пути).
	sms.joined[7] = true
	out, err = svc.Suggestions(ctx, 7, 1000)
	if err != nil {
		t.Fatalf("suggestions joined: %v", err)
	}
	if len(out.PendingSuggestions) != 0 {
		t.Fatalf("pending after join = %v, want empty", out.PendingSuggestions)
	}
	sms.joined[7] = false
	if err := svc.Dismiss(ctx, 7, domain.SuggestionPremiumSMSJobs); err != nil {
		t.Fatalf("dismiss premium: %v", err)
	}
	out, err = svc.Suggestions(ctx, 7, 1000)
	if err != nil {
		t.Fatalf("suggestions dismissed: %v", err)
	}
	if len(out.PendingSuggestions) != 0 {
		t.Fatalf("pending after dismiss = %v, want empty", out.PendingSuggestions)
	}
	if len(out.DismissedSuggestions) != 1 || out.DismissedSuggestions[0] != domain.SuggestionPremiumSMSJobs {
		t.Fatalf("dismissed = %v, want [PREMIUM_SMSJOBS]", out.DismissedSuggestions)
	}
}

func TestPromoDismissIdempotentAndBounded(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPromoSuggestionStore()
	svc := New(store, nil)
	if err := svc.Dismiss(ctx, 7, "A"); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	if err := svc.Dismiss(ctx, 7, "A"); err != nil {
		t.Fatalf("re-dismiss: %v", err)
	}
	if err := svc.Dismiss(ctx, 7, "   "); err != nil {
		t.Fatalf("dismiss blank: %v", err)
	}
	dismissed, err := store.DismissedSuggestions(ctx, 7)
	if err != nil {
		t.Fatalf("dismissed: %v", err)
	}
	if len(dismissed) != 1 || dismissed[0] != "A" {
		t.Fatalf("dismissed = %v, want single [A]", dismissed)
	}
	// Снятие закрытия (пере-выдача доступа) возвращает подсказку.
	if err := store.ClearSuggestionDismissal(ctx, 7, domain.SuggestionPremiumSMSJobs); err != nil {
		t.Fatalf("clear unrelated: %v", err)
	}
	if err := store.ClearSuggestionDismissal(ctx, 7, "A"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	dismissed, err = store.DismissedSuggestions(ctx, 7)
	if err != nil {
		t.Fatalf("dismissed after clear: %v", err)
	}
	if len(dismissed) != 0 {
		t.Fatalf("dismissed = %v, want empty", dismissed)
	}
}
