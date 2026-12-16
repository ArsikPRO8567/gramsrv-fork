package rpc

import (
        "context"
        "testing"

        "github.com/iamxvbaba/td/clock"
        "github.com/iamxvbaba/td/tgerr"
        "go.uber.org/zap/zaptest"

        "telesrv/internal/domain"
)

// Раунд 70: гейт удалённого аккаунта — живые сессии (reset_sessions=false
// при удалении) отвечают DELETED_METHOD_INVALID на всё, кроме просмотра
// сохранённых чатов и избранного; обычные аккаунты не затрагиваются.

func newDeletedGateRouter(t *testing.T, users map[int64]domain.User) *Router {
        t.Helper()
        return New(
                Config{DC: 2, IP: "127.0.0.1", Port: 2398},
                Deps{Users: mapUsersService{users: users}},
                zaptest.NewLogger(t),
                clock.System,
        )
}

func TestDeletedGateBlocksEverythingButSavedChatsForDeletedCaller(t *testing.T) {
        const deletedUserID = int64(1001)
        router := newDeletedGateRouter(t, map[int64]domain.User{
                deletedUserID: {ID: deletedUserID, Deleted: true, DeletedAt: 1_800_000_000},
        })
        ctx := WithUserID(context.Background(), deletedUserID)

        // Разрешённая поверхность — просмотр сохранённых чатов и избранного.
        for _, method := range []string{
                "messages.getSavedDialogs",
                "messages.getSavedDialogsByID",
                "messages.getPinnedSavedDialogs",
                "messages.getSavedHistory",
                "messages.readSavedHistory",
        } {
                if err := router.checkDeletedRPC(ctx, method); err != nil {
                        t.Fatalf("checkDeletedRPC(%q) = %v, want nil for deleted caller", method, err)
                }
        }
        // Всё остальное — DELETED_METHOD_INVALID.
        for _, method := range []string{
                "messages.sendMessage",
                "messages.getHistory",
                "users.getUsers",
                "payments.getSavedStarGifts",
                "account.updateProfile",
                "contacts.resolveUsername",
        } {
                err := router.checkDeletedRPC(ctx, method)
                if !tgerr.Is(err, "DELETED_METHOD_INVALID") {
                        t.Fatalf("checkDeletedRPC(%q) = %v, want DELETED_METHOD_INVALID", method, err)
                }
        }
}

func TestDeletedGateSkipsActiveAccounts(t *testing.T) {
        const activeUserID = int64(1002)
        router := newDeletedGateRouter(t, map[int64]domain.User{
                activeUserID: {ID: activeUserID, FirstName: "Active"},
        })
        ctx := WithUserID(context.Background(), activeUserID)
        for _, method := range []string{"messages.sendMessage", "messages.getSavedDialogs", "users.getUsers"} {
                if err := router.checkDeletedRPC(ctx, method); err != nil {
                        t.Fatalf("checkDeletedRPC(%q) = %v, want nil for active caller", method, err)
                }
        }
}

func TestDeletedGateInvalidationResetsCache(t *testing.T) {
        const userID = int64(1003)
        router := newDeletedGateRouter(t, map[int64]domain.User{
                userID: {ID: userID, FirstName: "Live"},
        })
        ctx := WithUserID(context.Background(), userID)
        // Прогрев кеша: аккаунт активен.
        if err := router.checkDeletedRPC(ctx, "messages.sendMessage"); err != nil {
                t.Fatalf("warm-up check = %v, want nil", err)
        }
        if router.deletedGate == nil || router.deletedGate.userID != userID || router.deletedGate.deleted {
                t.Fatalf("gate cache not warmed: %+v", router.deletedGate)
        }
        // Восстановление после удаления — инвалидация сбрасывает кеш.
        router.invalidateDeletedGate(userID)
        if router.deletedGate != nil {
                t.Fatalf("gate cache not invalidated: %+v", router.deletedGate)
        }
        if err := router.checkDeletedRPC(ctx, "messages.sendMessage"); err != nil {
                t.Fatalf("post-invalidation check = %v, want nil", err)
        }
}

func TestDeletedGateAppliesToEveryMethodOutsideAllowlist(t *testing.T) {
        // Гейт обязателен для любого метода вне разрешённой поверхности —
        // незнакомые мутации не должны обходить режим удалённого аккаунта.
        if deletedGateAppliesToMethod("messages.getSavedDialogs") {
                t.Fatal("saved dialogs view must bypass the gate")
        }
        if !deletedGateAppliesToMethod("future.performNewMutation") {
                t.Fatal("unknown mutation must pass the gate")
        }
}
