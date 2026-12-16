package admin

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// Раунд 68: расширенные параметры заморозки — «сбросить все сессии»,
// «заблокировать логин по номеру» (users.phone_number_banned),
// «отображать значок заморозки». Проверяются операторская панель
// (SetAccountFrozen), мост команд 777000 (ApplyAccountFreeze) и
// восстановление входа при разморозке.

func freezeExtendedService(t *testing.T) (*Service, *fakeRestrictionStore, *fakeUsersService, *fakeAuthService, *fakeRevoker) {
	t.Helper()
	restrictions := &fakeRestrictionStore{}
	users := &fakeUsersService{users: map[int64]domain.User{
		1001: {ID: 1001, Phone: "9991234567", FirstName: "Target"},
		1002: {ID: 1002, Phone: "9997654321", FirstName: "Service", Support: false},
	}}
	auth := &fakeAuthService{items: []domain.Authorization{
		{Hash: 11, AuthKeyID: [8]byte{1}},
		{Hash: 12, AuthKeyID: [8]byte{2}},
	}}
	revoker := &fakeRevoker{}
	svc := NewService(Dependencies{
		Commands:     newMemoryCommandRepo(),
		Restrictions: restrictions,
		Users:        users,
		Auth:         auth,
		Revoker:      revoker,
		Now:          fixedNow,
	})
	return svc, restrictions, users, auth, revoker
}

func TestSetAccountFrozenExtendedParametersRoundtrip(t *testing.T) {
	ctx := context.Background()
	svc, restrictions, users, _, revoker := freezeExtendedService(t)

	showBadge := false
	exec, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta:     CommandMeta{CommandID: "freeze-ext", Actor: "ops", Reason: "spam"},
		UserID:          1001,
		Frozen:          true,
		Until:           fixedNow().Add(24 * time.Hour),
		AppealURL:       "https://appeals.example.test/1001",
		ResetSessions:   true,
		BlockPhoneLogin: true,
		ShowBadge:       &showBadge,
	})
	if err != nil {
		t.Fatalf("SetAccountFrozen: %v", err)
	}
	if exec.Details["reset_sessions"] != true || exec.Details["block_phone_login"] != true {
		t.Fatalf("details = %+v, want extended parameters", exec.Details)
	}
	if revoked, ok := exec.Details["reset_sessions_revoked"].(int); !ok || revoked != 2 {
		t.Fatalf("reset_sessions_revoked = %+v, want 2 sessions", exec.Details["reset_sessions_revoked"])
	}
	if len(revoker.keys) != 2 {
		t.Fatalf("revoked auth keys = %d, want 2", len(revoker.keys))
	}
	if blocked, ok := exec.Details["phone_login_blocked"].(bool); !ok || !blocked {
		t.Fatalf("phone_login_blocked = %+v, want true", exec.Details["phone_login_blocked"])
	}
	if banned, _ := users.PhoneNumberBanned(ctx, 1001); !banned {
		t.Fatal("users.phone_number_banned = false, want true after freeze with block_phone_login")
	}
	got := restrictions.items[1001]
	if !got.Frozen || !got.ResetSessions || got.ShowBadge || !got.BlockPhoneLogin {
		t.Fatalf("stored freeze = %+v, want frozen with reset=true block=true badge=false", got)
	}

	// Разморозка: вход восстанавливается всегда, параметры обнуляются.
	if _, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta: CommandMeta{CommandID: "unfreeze-ext", Actor: "ops", Reason: "appeal accepted"},
		UserID:      1001,
	}); err != nil {
		t.Fatalf("unfreeze: %v", err)
	}
	if banned, _ := users.PhoneNumberBanned(ctx, 1001); banned {
		t.Fatal("users.phone_number_banned = true after unfreeze, want false (login restored)")
	}
	after := restrictions.items[1001]
	if after.Frozen || after.ResetSessions || after.BlockPhoneLogin || after.ShowBadge {
		t.Fatalf("stored unfrozen state = %+v, want clean overlay-free row", after)
	}
}

func TestSetAccountFrozenDefaultsBadgeOn(t *testing.T) {
	ctx := context.Background()
	svc, restrictions, _, _, _ := freezeExtendedService(t)
	if _, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta: CommandMeta{CommandID: "freeze-default", Actor: "ops", Reason: "spam"},
		UserID:      1001,
		Frozen:      true,
		Until:       fixedNow().Add(time.Hour),
		AppealURL:   "https://appeals.example.test",
	}); err != nil {
		t.Fatalf("SetAccountFrozen: %v", err)
	}
	got := restrictions.items[1001]
	if !got.ShowBadge {
		t.Fatalf("show_badge = false, want default true (official freeze look)")
	}
	if got.ResetSessions || got.BlockPhoneLogin {
		t.Fatalf("defaults reset_sessions/block_phone_login = %v/%v, want false", got.ResetSessions, got.BlockPhoneLogin)
	}
}

func TestSetAccountFrozenUpdateKeepsExtendedParameters(t *testing.T) {
	ctx := context.Background()
	svc, restrictions, _, _, _ := freezeExtendedService(t)
	first := SetAccountFrozenRequest{
		CommandMeta:     CommandMeta{CommandID: "freeze-1", Actor: "ops", Reason: "spam"},
		UserID:          1001,
		Frozen:          true,
		Until:           fixedNow().Add(time.Hour),
		AppealURL:       "https://appeals.example.test",
		ResetSessions:   true,
		BlockPhoneLogin: true,
	}
	if _, err := svc.SetAccountFrozen(ctx, first); err != nil {
		t.Fatalf("first freeze: %v", err)
	}
	// Повторная заморозка обновляет until/appeal_url; операторский запрос —
	// авторитетный источник настроек: панель всегда шлёт явные значения,
	// поэтому не переданные флаги трактуются как «выключено» (панель так и
	// снимает настройки). Сохранение прежних параметров при повторной
	// команде /freeze делает rpc-мост (service_account_freeze_commands).
	second := SetAccountFrozenRequest{
		CommandMeta: CommandMeta{CommandID: "freeze-2", Actor: "ops", Reason: "spam"},
		UserID:      1001,
		Frozen:      true,
		Until:       fixedNow().Add(48 * time.Hour),
		AppealURL:   "https://appeals.example.test/v2",
	}
	if _, err := svc.SetAccountFrozen(ctx, second); err != nil {
		t.Fatalf("re-freeze: %v", err)
	}
	got := restrictions.items[1001]
	if !got.Until.Equal(fixedNow().Add(48*time.Hour)) || got.AppealURL != "https://appeals.example.test/v2" {
		t.Fatalf("re-freeze params = %v/%q, want updated", got.Until, got.AppealURL)
	}
	if got.ResetSessions || got.BlockPhoneLogin {
		t.Fatalf("panel re-freeze without flags kept old settings: %+v", got)
	}
}

func TestApplyAccountFreezeBridgesServiceCommand(t *testing.T) {
	ctx := context.Background()
	svc, restrictions, users, _, _ := freezeExtendedService(t)

	// Команда /freeze: доменная модель без admin-типов.
	applied, err := svc.ApplyAccountFreeze(ctx, domain.AccountFreeze{
		UserID:          1001,
		Frozen:          true,
		ShowBadge:       true,
		Until:           fixedNow().Add(72 * time.Hour),
		AppealURL:       "https://appeals.example.test/cmd",
		BlockPhoneLogin: true,
		Actor:           "service_account:2002",
		CommandID:       "777000cmd:freeze:2002:1001:42",
	})
	if err != nil {
		t.Fatalf("ApplyAccountFreeze: %v", err)
	}
	if !applied.Frozen || !applied.ShowBadge || !applied.BlockPhoneLogin {
		t.Fatalf("applied freeze = %+v", applied)
	}
	if banned, _ := users.PhoneNumberBanned(ctx, 1001); !banned {
		t.Fatal("phone ban not set by service command")
	}
	if got := restrictions.items[1001]; !got.Frozen || got.AppealURL != "https://appeals.example.test/cmd" {
		t.Fatalf("stored = %+v", got)
	}

	// Команда /unfreeze: данные и вход восстанавливаются.
	restored, err := svc.ApplyAccountFreeze(ctx, domain.AccountFreeze{
		UserID:    1001,
		Frozen:    false,
		Actor:     "service_account:2002",
		CommandID: "777000cmd:unfreeze:2002:1001:43",
	})
	if err != nil {
		t.Fatalf("ApplyAccountFreeze(unfreeze): %v", err)
	}
	if restored.Frozen || restored.ShowBadge || restored.BlockPhoneLogin {
		t.Fatalf("restored freeze = %+v, want clean row", restored)
	}
	if banned, _ := users.PhoneNumberBanned(ctx, 1001); banned {
		t.Fatal("phone ban survived unfreeze, login must be restored")
	}

	if _, err := svc.ApplyAccountFreeze(ctx, domain.AccountFreeze{UserID: 0, Frozen: true}); err == nil {
		t.Fatal("ApplyAccountFreeze without user id succeeded")
	}
}

func TestCanSendMessagesToAllowsAppealTargets(t *testing.T) {
	ctx := context.Background()
	restrictions := &fakeRestrictionStore{items: map[int64]domain.AccountFreeze{
		1001: {UserID: 1001, Frozen: true, ShowBadge: true, Version: 2,
			Since: fixedNow(), Until: fixedNow().Add(time.Hour), AppealURL: "https://appeals.example.test"},
	}}
	users := &fakeUsersService{users: map[int64]domain.User{
		1001: {ID: 1001, Phone: "9991234567"},
		2002: {ID: 2002, Support: true},
		2003: {ID: 2003},
		3001: {ID: 3001},
	}}
	users.serviceAccounts = map[int64]bool{3001: true}
	svc := NewService(Dependencies{
		Restrictions:         restrictions,
		Users:                users,
		FreezeAllowedPeerIDs: []int64{4001},
		Now:                  fixedNow,
	})

	// Не замороженный — ограничений нет.
	if err := svc.CanSendMessagesTo(ctx, 2003, 1001); err != nil {
		t.Fatalf("unfrozen sender blocked: %v", err)
	}
	// 777000 разрешён всегда (спам-бот апелляции).
	if err := svc.CanSendMessagesTo(ctx, 1001, domain.OfficialSystemUserID); err != nil {
		t.Fatalf("777000 blocked: %v", err)
	}
	// .env белый список.
	if err := svc.CanSendMessagesTo(ctx, 1001, 4001); err != nil {
		t.Fatalf("config allowlist blocked: %v", err)
	}
	// support-аккаунт разрешён.
	if err := svc.CanSendMessagesTo(ctx, 1001, 2002); err != nil {
		t.Fatalf("support target blocked: %v", err)
	}
	// сервисный аккаунт разрешён.
	if err := svc.CanSendMessagesTo(ctx, 1001, 3001); err != nil {
		t.Fatalf("service account target blocked: %v", err)
	}
	// обычный пользователь запрещён.
	if err := svc.CanSendMessagesTo(ctx, 1001, 2003); err != domain.ErrUserFrozen {
		t.Fatalf("ordinary target error = %v, want ErrUserFrozen", err)
	}
}

func TestFreezeAllowedPeersIncludesOfficial(t *testing.T) {
	ctx := context.Background()
	restrictions := &fakeRestrictionStore{items: map[int64]domain.AccountFreeze{
		1001: {UserID: 1001, Frozen: true, ShowBadge: true, Version: 2,
			Since: fixedNow(), Until: fixedNow().Add(time.Hour), AppealURL: "https://appeals.example.test"},
	}}
	svc := NewService(Dependencies{
		Restrictions:         restrictions,
		FreezeAllowedPeerIDs: []int64{0, 4001, 4001},
		Now:                  fixedNow,
	})
	peers, err := svc.FreezeAllowedPeers(ctx, 1001)
	if err != nil {
		t.Fatalf("FreezeAllowedPeers: %v", err)
	}
	if len(peers) != 2 || peers[0] != domain.OfficialSystemUserID || peers[1] != 4001 {
		t.Fatalf("peers = %v, want [777000 4001] deduplicated", peers)
	}
	if peers2, err := svc.FreezeAllowedPeers(ctx, 2002); err != nil || peers2 != nil {
		t.Fatalf("unfrozen peers = %v err=%v, want nil", peers2, err)
	}
}

// TestSetAccountFrozenUsernameBannedSideEffects (раунд 70) — заморозка с
// «заблокировать юзернейм при удалении» сразу резервирует users.username_banned,
// разморозка снимает его всегда (юзернейм снова доступен владельцу).
func TestSetAccountFrozenUsernameBannedSideEffects(t *testing.T) {
	ctx := context.Background()
	svc, _, users, _, _ := freezeExtendedService(t)

	exec, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta:    CommandMeta{CommandID: "freeze-username", Actor: "ops", Reason: "spam"},
		UserID:         1001,
		Frozen:         true,
		Until:          fixedNow().Add(24 * time.Hour),
		AppealURL:      "https://appeals.example.test/1001",
		UsernameBanned: true,
	})
	if err != nil {
		t.Fatalf("SetAccountFrozen: %v", err)
	}
	t.Logf("freeze details: %+v", exec.Details)
	if !users.usernameBanned[1001] {
		t.Fatalf("username_banned flag not set at freeze; details=%+v", exec.Details)
	}
	// Повторная заморозка без флага НЕ снимает резерв (снимает только разморозка).
	if _, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta: CommandMeta{CommandID: "freeze-username-2", Actor: "ops", Reason: "spam"},
		UserID:      1001,
		Frozen:      true,
		Until:       fixedNow().Add(48 * time.Hour),
		AppealURL:   "https://appeals.example.test/1001",
	}); err != nil {
		t.Fatalf("refreeze: %v", err)
	}
	if !users.usernameBanned[1001] {
		t.Fatal("refreeze without flag must keep the username reserved")
	}
	if _, err := svc.SetAccountFrozen(ctx, SetAccountFrozenRequest{
		CommandMeta: CommandMeta{CommandID: "unfreeze-username", Actor: "ops", Reason: "appeal upheld"},
		UserID:      1001,
		Frozen:      false,
	}); err != nil {
		t.Fatalf("unfreeze: %v", err)
	}
	if users.usernameBanned[1001] {
		t.Fatal("unfreeze must release the reserved username")
	}
}
