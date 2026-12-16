package rpc

import (
	"context"
)

// Раунд 70: гейт удалённого аккаунта.
//
// Удаление по истечении заморозки (freeze_expiry) и ручное удаление из
// панели (admin_delete) выполняются восстанавливающим путём: по решению
// оператора сессии аккаунта могут остаться жить (разовая настройка удаления
// «сбрасывать ли сессии», по умолчанию включена — тогда сессий нет и гейт
// недостижим). Живой сессии удалённого аккаунта доступен только просмотр
// сохранённых чатов и избранного («Избранное» = Saved Messages):
//
//	messages.getSavedDialogs / getSavedDialogsByID / getPinnedSavedDialogs —
//	список сохранённых чатов;
//	messages.getSavedHistory — содержимое сохранённого чата;
//	messages.readSavedHistory — отметка прочитанности при просмотре.
//
// Все прочие методы отвечают DELETED_METHOD_INVALID. Гейт стоит перед
// заморозочным (frozen_gate): удалённый аккаунт строже замороженного.

// deletedAllowedMethods — единственная доступная удалённому аккаунту
// поверхность (просмотр сохранённых чатов и избранного).
var deletedAllowedMethods = map[string]struct{}{
	"messages.getSavedDialogs":       {},
	"messages.getSavedDialogsByID":   {},
	"messages.getPinnedSavedDialogs": {},
	"messages.getSavedHistory":       {},
	"messages.readSavedHistory":      {},
}

// deletedGateCache — одноэлементный процесс-локальный кеш признака «аккаунт
// удалён» последнего проверявшегося вызывателя. Гейт работает на каждом RPC,
// поэтому состояние загрузчика пользователей кешируется коротким TTL:
// удаление и восстановление — редкие события, а явные точки инвалидации
// (воркер удаления, admin-хук заморозки) сбрасывают кеш немедленно.
type deletedGateCache struct {
	userID  int64
	deleted bool
	expires int64
}

const deletedGateCacheTTLSeconds = 30

func (r *Router) deletedGateLookup(userID int64, now int64) (bool, bool) {
	r.deletedGateMu.Lock()
	defer r.deletedGateMu.Unlock()
	if r.deletedGate == nil || r.deletedGate.userID != userID || now >= r.deletedGate.expires {
		return false, false
	}
	return true, r.deletedGate.deleted
}

func (r *Router) deletedGateStore(userID int64, deleted bool, now int64) {
	r.deletedGateMu.Lock()
	defer r.deletedGateMu.Unlock()
	r.deletedGate = &deletedGateCache{userID: userID, deleted: deleted, expires: now + deletedGateCacheTTLSeconds}
}

// checkDeletedRPC — гейт методов для удалённого аккаунта (см. выше).
// Вызывается для каждого RPC до заморозочного гейта; разрешённая
// поверхность и неавторизованные вызовы проверяются без загрузки юзера.
func (r *Router) checkDeletedRPC(ctx context.Context, method string) error {
	if r == nil || r.deps.Users == nil {
		return nil
	}
	if _, allowed := deletedAllowedMethods[method]; allowed {
		return nil
	}
	userID, authorized := UserIDFrom(ctx)
	if !authorized || userID == 0 {
		return nil
	}
	now := r.clock.Now().Unix()
	if cached, ok := r.deletedGateLookup(userID, now); ok {
		if cached {
			return deletedMethodInvalidErr()
		}
		return nil
	}
	user, found, err := r.deps.Users.ByID(ctx, userID, userID)
	if err != nil {
		return internalErr()
	}
	deleted := found && user.Deleted
	r.deletedGateStore(userID, deleted, now)
	if deleted {
		return deletedMethodInvalidErr()
	}
	return nil
}

// invalidateDeletedGate сбрасывает кеш гейта при изменении состояния
// удаления аккаунта (удаление/восстановление).
func (r *Router) invalidateDeletedGate(userID int64) {
	if r == nil {
		return
	}
	r.deletedGateMu.Lock()
	defer r.deletedGateMu.Unlock()
	if r.deletedGate != nil && r.deletedGate.userID == userID {
		r.deletedGate = nil
	}
}

// deletedGateAppliesToMethod — метод вне разрешённой удалённому аккаунту
// поверхности (проходит через проверку состояния удаления).
func deletedGateAppliesToMethod(method string) bool {
	_, allowed := deletedAllowedMethods[method]
	return !allowed
}
