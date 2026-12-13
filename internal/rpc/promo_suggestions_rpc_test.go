package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	promoapp "telesrv/internal/app/promo"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// Раунд 66: suggestions (уведомления вверху чатов, help.getPromoData) —
// кастомное уведомление из админки (всем пользователям), подсказка
// PREMIUM_SMSJOBS для участников peer-to-peer login program и персистентные
// закрытия (help.dismissSuggestion).

func newPromoSuggestionsFixture(t *testing.T) (*rpcChannelFixture, *memory.PromoSuggestionStore, *memory.SMSJobStore, *appusers.Service) {
	t.Helper()
	userStore := memory.NewUserStore()
	channelStore := memory.NewChannelStore()
	usersService := appusers.NewService(userStore)
	smsStore := memory.NewSMSJobStore(userStore)
	promoStore := memory.NewPromoSuggestionStore()
	f := &rpcChannelFixture{
		t:        t,
		ctx:      context.Background(),
		users:    userStore,
		channels: channelStore,
		router: New(Config{}, Deps{
			Users:            usersService,
			Factchecker:      usersService,
			Channels:         appchannels.NewService(channelStore),
			SMSJobs:          smsStore,
			PromoSuggestions: promoapp.New(promoStore, smsStore),
			GiftActorRules:   userStore,
		}, zaptest.NewLogger(t), clock.System),
	}
	return f, promoStore, smsStore, usersService
}

// Без PromoSuggestions-депа getPromoData отвечает promoDataEmpty (старое
// поведение) — с ним авторизованному пользователю всегда отдаётся полный
// help.promoData с пустыми списками, если показывать нечего.
func TestHelpGetPromoDataWithoutService(t *testing.T) {
	userStore := memory.NewUserStore()
	usersService := appusers.NewService(userStore)
	f := &rpcChannelFixture{
		t:        t,
		ctx:      context.Background(),
		users:    userStore,
		channels: memory.NewChannelStore(),
		router: New(Config{}, Deps{
			Users:          usersService,
			Factchecker:    usersService,
			Channels:       appchannels.NewService(memory.NewChannelStore()),
			GiftActorRules: userStore,
		}, zaptest.NewLogger(t), clock.System),
	}
	user := f.user(9141, "15550009141", "Plain")
	promo, err := f.router.onHelpGetPromoData(f.userCtx(user))
	if err != nil {
		t.Fatalf("getPromoData without dep: %v", err)
	}
	if _, ok := promo.(*tg.HelpPromoDataEmpty); !ok {
		t.Fatalf("promo = %T, want HelpPromoDataEmpty", promo)
	}
}

func TestHelpGetPromoDataSuggestionsFlow(t *testing.T) {
	f, promoStore, _, usersService := newPromoSuggestionsFixture(t)
	r := f.router
	user := f.user(9142, "15550009142", "Eligible")
	ctx := f.userCtx(user)

	// Обычному пользователю без уведомлений — полный promoData с пустыми
	// списками (официальные клиенты обрабатывают его без баннеров).
	promo, err := r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData: %v", err)
	}
	data, ok := promo.(*tg.HelpPromoData)
	if !ok {
		t.Fatalf("promo = %T, want HelpPromoData", promo)
	}
	if len(data.PendingSuggestions) != 0 || len(data.DismissedSuggestions) != 0 {
		if _, hasCustom := data.GetCustomPendingSuggestion(); hasCustom {
			t.Fatalf("promo = %+v, want empty lists", data)
		}
	}
	if data.Expires <= 0 {
		t.Fatalf("expires = %d, want positive", data.Expires)
	}

	// Выдача доступа к peer-to-peer login program публикует подсказку
	// PREMIUM_SMSJOBS (уведомление вверху чатов с меню «Premium за смс»).
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	promo, err = r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData eligible: %v", err)
	}
	data = promo.(*tg.HelpPromoData)
	if len(data.PendingSuggestions) != 1 || data.PendingSuggestions[0] != domain.SuggestionPremiumSMSJobs {
		t.Fatalf("pending = %v, want [PREMIUM_SMSJOBS]", data.PendingSuggestions)
	}

	// Кастомное уведомление из админки — всем пользователям (включая этого).
	if err := promoStore.UpsertCustomSuggestion(context.Background(), domain.CustomSuggestion{
		Suggestion:  "custom_feed01",
		Title:       "Официальный канал",
		Description: "Подпишитесь на новости",
		URL:         "https://example.org/news",
		Enabled:     true,
		UpdatedAt:   1700000000,
	}); err != nil {
		t.Fatalf("upsert custom: %v", err)
	}
	promo, err = r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData custom: %v", err)
	}
	data = promo.(*tg.HelpPromoData)
	custom, ok := data.GetCustomPendingSuggestion()
	if !ok || custom.Suggestion != "custom_feed01" || custom.Title.Text != "Официальный канал" ||
		custom.Description.Text != "Подпишитесь на новости" || custom.URL != "https://example.org/news" {
		t.Fatalf("custom suggestion = %+v ok=%v, want published fields", custom, ok)
	}

	// Крестик на баннере → help.dismissSuggestion: подсказки исчезают из
	// pending и custom, но остаются в dismissed_suggestions.
	if ok, err := r.onHelpDismissSuggestion(ctx, &tg.HelpDismissSuggestionRequest{Suggestion: "custom_feed01"}); err != nil || !ok {
		t.Fatalf("dismiss custom = %v, %v", ok, err)
	}
	if ok, err := r.onHelpDismissSuggestion(ctx, &tg.HelpDismissSuggestionRequest{Suggestion: domain.SuggestionPremiumSMSJobs}); err != nil || !ok {
		t.Fatalf("dismiss premium = %v, %v", ok, err)
	}
	promo, err = r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData after dismiss: %v", err)
	}
	data = promo.(*tg.HelpPromoData)
	if len(data.PendingSuggestions) != 0 {
		if _, hasCustom := data.GetCustomPendingSuggestion(); hasCustom {
			t.Fatalf("promo after dismiss = %+v, want no banners", data)
		}
		t.Fatalf("promo after dismiss = %+v, want no banners", data)
	}
	if len(data.DismissedSuggestions) != 2 {
		t.Fatalf("dismissed = %v, want two ids", data.DismissedSuggestions)
	}

	// Повторная публикация кастомного уведомления (новый идентификатор)
	// снова видна пользователю, закрывшему прежнюю подсказку.
	if err := promoStore.UpsertCustomSuggestion(context.Background(), domain.CustomSuggestion{
		Suggestion: "custom_feed02",
		Title:      "Новое уведомление",
		Enabled:    true,
		UpdatedAt:  1700000001,
	}); err != nil {
		t.Fatalf("republish custom: %v", err)
	}
	promo, err = r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData republished: %v", err)
	}
	data = promo.(*tg.HelpPromoData)
	if custom, ok := data.GetCustomPendingSuggestion(); !ok || custom.Suggestion != "custom_feed02" {
		t.Fatalf("custom after republish = %+v ok=%v, want new id", custom, ok)
	}
}

// Подключение программы (smsjobs.join) убирает приглашение PREMIUM_SMSJOBS
// (клиент при подключении удаляет подсказку и шлёт dismissSuggestion).
func TestHelpGetPromoDataPremiumSMSJobsJoined(t *testing.T) {
	f, _, _, usersService := newPromoSuggestionsFixture(t)
	r := f.router
	user := f.user(9143, "15550009143", "Joiner")
	ctx := f.userCtx(user)

	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	if ok, err := r.onSMSJobsJoin(ctx, &tg.SMSJobsJoinRequest{}); err != nil || !ok {
		t.Fatalf("join = %v, %v", ok, err)
	}
	promo, err := r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData after join: %v", err)
	}
	data := promo.(*tg.HelpPromoData)
	for _, suggestion := range data.PendingSuggestions {
		if suggestion == domain.SuggestionPremiumSMSJobs {
			t.Fatalf("pending after join = %v, want no PREMIUM_SMSJOBS", data.PendingSuggestions)
		}
	}
}

// Пере-выдача доступа оператором: admin.Service.SetSMSJobsAvailable снимает
// закрытие PREMIUM_SMSJOBS — проверяется в internal/admin (там объединены
// users-флаг и suggestions-стор). Здесь проверяем, что закрытая подсказка
// устойчива к обычной смене флага users-сервисом: закрытие хранится по
// идентификатору и не снимается самопроизвольно.
func TestHelpGetPromoDataDismissalPersistsAcrossFlagToggle(t *testing.T) {
	f, _, _, usersService := newPromoSuggestionsFixture(t)
	r := f.router
	user := f.user(9144, "15550009144", "Toggled")
	ctx := f.userCtx(user)

	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	if ok, err := r.onHelpDismissSuggestion(ctx, &tg.HelpDismissSuggestionRequest{Suggestion: domain.SuggestionPremiumSMSJobs}); err != nil || !ok {
		t.Fatalf("dismiss premium = %v, %v", ok, err)
	}
	promo, err := r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData dismissed: %v", err)
	}
	if data := promo.(*tg.HelpPromoData); len(data.PendingSuggestions) != 0 {
		t.Fatalf("pending after dismiss = %v, want empty", data.PendingSuggestions)
	}
	// Смена флага без админ-слоя не возвращает закрытую подсказку.
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, false); err != nil {
		t.Fatalf("unset smsjobs_available: %v", err)
	}
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("re-set smsjobs_available: %v", err)
	}
	promo, err = r.onHelpGetPromoData(ctx)
	if err != nil {
		t.Fatalf("getPromoData regranted: %v", err)
	}
	data := promo.(*tg.HelpPromoData)
	for _, suggestion := range data.PendingSuggestions {
		if suggestion == domain.SuggestionPremiumSMSJobs {
			t.Fatalf("pending after toggle = %v, want closed suggestion hidden", data.PendingSuggestions)
		}
	}
}
