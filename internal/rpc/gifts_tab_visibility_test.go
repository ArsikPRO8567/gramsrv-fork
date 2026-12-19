package rpc

import (
	"context"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Раунд 71: вкладка подарков замороженного и удалённого аккаунта скрывается
// целиком. Клиент гейтит секцию Gifts профиля на stargifts_count>0, поэтому
// оверлей снимает условное поле stargifts_count из userFull — иначе клиент
// показывает вкладку с количеством, но с пустым списком (список уже не
// отдаётся: peerGiftsHiddenForOwner в payments.getSavedStarGifts).

func TestGiftsTabHiddenForFrozenUser(t *testing.T) {
	freeze := domain.AccountFreeze{
		UserID:    1001,
		Frozen:    true,
		ShowBadge: true,
		Since:     time.Unix(1_700_000_000, 0).UTC(),
	}
	r := New(Config{}, Deps{
		AccountFreeze: &frozenGateFreezeProvider{freeze: freeze, found: true},
	}, zap.NewNop(), clock.System)

	full := &tg.UserFull{ID: 1001}
	full.SetStargiftsCount(5)

	r.applyGiftsTabVisibilityToUserFull(context.Background(), domain.User{ID: 1001}, full)

	if n, ok := full.GetStargiftsCount(); ok {
		t.Fatalf("stargifts_count = %d still set for frozen user, want unset", n)
	}
}

func TestGiftsTabHiddenForDeletedUser(t *testing.T) {
	r := New(Config{}, Deps{}, zap.NewNop(), clock.System)

	full := &tg.UserFull{ID: 1002}
	full.SetStargiftsCount(7)

	r.applyGiftsTabVisibilityToUserFull(context.Background(), domain.User{ID: 1002, Deleted: true}, full)

	if n, ok := full.GetStargiftsCount(); ok {
		t.Fatalf("stargifts_count = %d still set for deleted user, want unset", n)
	}
}

func TestGiftsTabKeptForLiveUser(t *testing.T) {
	freeze := domain.AccountFreeze{
		UserID: 1001,
		Frozen: false,
		Since:  time.Unix(1_700_000_000, 0).UTC(),
	}
	r := New(Config{}, Deps{
		AccountFreeze: &frozenGateFreezeProvider{freeze: freeze, found: true},
	}, zap.NewNop(), clock.System)

	full := &tg.UserFull{ID: 1001}
	full.SetStargiftsCount(5)

	r.applyGiftsTabVisibilityToUserFull(context.Background(), domain.User{ID: 1001}, full)

	if n, ok := full.GetStargiftsCount(); !ok || n != 5 {
		t.Fatalf("stargifts_count = %d ok=%v, want 5 kept for live user", n, ok)
	}
}

func TestGiftsTabFailOpenOnFreezeReadError(t *testing.T) {
	// Сбой чтения заморозки не блокирует проекцию — та же семантика
	// fail-open, что у peerGiftsHiddenForOwner: сбой хранилища не прячет
	// профиль и не выкидывает ошибку из users.getFullUser.
	r := New(Config{}, Deps{
		AccountFreeze: &frozenGateFreezeProvider{err: context.DeadlineExceeded},
	}, zap.NewNop(), clock.System)

	full := &tg.UserFull{ID: 1001}
	full.SetStargiftsCount(5)

	r.applyGiftsTabVisibilityToUserFull(context.Background(), domain.User{ID: 1001}, full)

	if n, ok := full.GetStargiftsCount(); !ok || n != 5 {
		t.Fatalf("stargifts_count = %d ok=%v, want kept on freeze read error", n, ok)
	}
}
