package rpc

// Раунд 65: проекция гифткодов payments.checkGiftCode. Коды-призы (as_prize)
// несут from_id/to_id и via_giveaway — клиент рисует «Подарочную ссылку» с
// таблицей (скрин 2). Персональные коды (is_giftcode) не несут ни from_id,
// ни to_id — клиент рисует вид «Вам подарили» без таблицы (скрин 1): при
// выставленном from_id клиент рисует таблицу «От/Кому» даже без
// via_giveaway, что и ломало вид персональных кодов в раундах 62-64.

import (
	"context"
	"testing"
	"time"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type giftCodeOnlyPremium struct {
	*fakePremiumRPCService
	code domain.PremiumGiftCode
}

func (f *giftCodeOnlyPremium) GiftCode(context.Context, string) (domain.PremiumGiftCode, bool, error) {
	return f.code, true, nil
}

func checkedGiftCodeProjection(t *testing.T, code domain.PremiumGiftCode) *tg.PaymentsCheckedGiftCode {
	t.Helper()
	users := memory.NewUserStore()
	viewer, err := users.Create(context.Background(), domain.User{
		AccessHash: 8301, Phone: "15550008301", FirstName: "Viewer",
	})
	if err != nil {
		t.Fatal(err)
	}
	router := New(Config{}, Deps{
		Users:   appusers.NewService(users),
		Premium: &giftCodeOnlyPremium{fakePremiumRPCService: &fakePremiumRPCService{}, code: code},
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(1_800_000_000, 0)})
	authCtx := WithUserID(context.Background(), viewer.ID)
	out, err := router.onPaymentsCheckGiftCode(authCtx, &tg.PaymentsCheckGiftCodeRequest{Slug: code.Slug})
	if err != nil {
		t.Fatalf("onPaymentsCheckGiftCode: %v", err)
	}
	return out
}

func TestCheckGiftCodePrizeKeepsGiveawayProjection(t *testing.T) {
	out := checkedGiftCodeProjection(t, domain.PremiumGiftCode{
		Slug: "prize-slug", Months: 12, DurationDays: 360, CreatedAt: 1_799_000_000,
		AsPrize: true, FromPeerType: domain.PremiumPeerUser, FromPeerID: 1001,
		ToPeerType: domain.PremiumPeerUser, ToPeerID: 1002,
	})
	if !out.ViaGiveaway {
		t.Fatal("as_prize code must set via_giveaway")
	}
	if fromID, ok := out.GetFromID(); !ok {
		t.Fatalf("as_prize from_id missing, want PeerUser")
	} else if _, isUser := fromID.(*tg.PeerUser); !isUser {
		t.Fatalf("as_prize from_id = %#v, want PeerUser", fromID)
	}
	if toID, ok := out.GetToID(); !ok || toID != 1002 {
		t.Fatalf("as_prize to_id = (%d,%v), want 1002", toID, ok)
	}
}

func TestCheckGiftCodePersonalHidesGiveawayProjection(t *testing.T) {
	out := checkedGiftCodeProjection(t, domain.PremiumGiftCode{
		Slug: "personal-slug", Months: 12, DurationDays: 360, CreatedAt: 1_799_000_000,
		AsPrize: false, FromPeerType: domain.PremiumPeerUser, FromPeerID: 1001,
		ToPeerType: domain.PremiumPeerUser, ToPeerID: 1002,
	})
	if out.ViaGiveaway {
		t.Fatal("is_giftcode code must not set via_giveaway")
	}
	if _, ok := out.GetFromID(); ok {
		t.Fatalf("is_giftcode from_id set, want unset (no table)")
	}
	if _, ok := out.GetToID(); ok {
		t.Fatalf("is_giftcode to_id set, want unset")
	}
	if out.GetDate() != 1_799_000_000 || out.Days != 360 {
		t.Fatalf("basic projection lost: date=%d days=%d", out.GetDate(), out.Days)
	}
}
