package postgres

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// Раунд 59: выпуск формы оплаты и settlement розыгрыша Premium
// (kind='premium_giveaway') в stars_purchase_forms / stars_purchase_commands.
// До миграции 0209 shape-констрейнты допускали только topup/gift/giveaway —
// INSERT с kind='premium_giveaway' нарушал stars_purchase_forms_shape_check
// (SQLSTATE 23514), и клиент получал INTERNAL_SERVER_ERROR на
// payments.getPaymentForm для розыгрыша Premium. Звёздный розыгрыш
// (kind='giveaway') проверяется рядом как эталон, который обязан продолжать
// работать.
func TestPremiumGiveawayPurchaseFormAndSettlementPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	suffix := randomSuffix(t)
	owner, err := users.Create(ctx, domain.User{AccessHash: 94311, Phone: "+1665944" + suffix + "01", FirstName: "PremiumGiveawayOwner", CountryCode: "1"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	channels := NewChannelStore(pool)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Premium Giveaway " + suffix, Megagroup: true,
		Date: 1_700_000_000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM premium_giveaways WHERE buyer_user_id=$1", owner.ID)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_giveaways WHERE buyer_user_id=$1", owner.ID)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_purchase_commands WHERE buyer_user_id=$1", owner.ID)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_purchase_forms WHERE buyer_user_id=$1", owner.ID)
		_, _ = pool.Exec(ctx, "DELETE FROM channels WHERE id=$1", channelID)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id=$1", owner.ID)
	})
	now := int(time.Now().Unix())
	store := NewStarsPurchaseStore(pool, nil, channels)

	premiumPurpose := &domain.StarsGiveawayPurchase{
		BoostPeer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID},
		CountriesISO2: []string{"US"}, RandomID: 9440001,
		UntilDate: now + 3*24*60*60, Users: 3, Months: 1,
		PrizeDescription: "Test premium giveaway",
	}
	issued, err := store.IssueStarsPurchaseForm(ctx, domain.StarsPurchaseForm{
		Kind: domain.StarsPurchasePremiumGiveaway, BuyerUserID: owner.ID, Giveaway: premiumPurpose,
		Stars: 500, Currency: "XTR", Amount: 500,
		IssuedAt: now, ExpiresAt: now + 600,
	})
	if err != nil {
		t.Fatalf("issue premium giveaway form: %v", err)
	}
	if issued.FormID == 0 {
		t.Fatal("premium giveaway form id is 0")
	}
	if string(issued.Kind) != "premium_giveaway" {
		t.Fatalf("issued kind = %q", issued.Kind)
	}

	starsPurpose := &domain.StarsGiveawayPurchase{
		BoostPeer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID},
		CountriesISO2: []string{"US"}, RandomID: 9440002,
		UntilDate: now + 3*24*60*60, Users: 2, PerUserStars: 500, YearlyBoosts: 4,
	}
	starsForm, err := store.IssueStarsPurchaseForm(ctx, domain.StarsPurchaseForm{
		Kind: domain.StarsPurchaseGiveaway, BuyerUserID: owner.ID, Giveaway: starsPurpose,
		Stars: 1000, Currency: "USD", Amount: 99,
		IssuedAt: now, ExpiresAt: now + 600,
	})
	if err != nil {
		t.Fatalf("issue stars giveaway form: %v", err)
	}
	if starsForm.FormID == 0 {
		t.Fatal("stars giveaway form id is 0")
	}

	// XTR-вариант списывает звёзды покупателя — даём баланс.
	if _, err := NewStarsStore(pool).Credit(ctx, owner.ID, 500, domain.StarsReasonGrant, domain.Peer{}, now, "", ""); err != nil {
		t.Fatalf("credit stars: %v", err)
	}
	// Settlement premium-розыгрыша обязан пройти целиком: канал-сообщение +
	// premium_giveaways + stars_purchase_commands (kind='premium_giveaway'
	// допускается 0209 в обоих shape-констрейнтах). До миграции settlement
	// падал на stars_purchase_commands_shape_check (SQLSTATE 23514).
	result, err := store.PurchaseStars(ctx, domain.StarsPurchaseRequest{
		StarsPurchaseForm: domain.StarsPurchaseForm{
			FormID: issued.FormID, Kind: domain.StarsPurchasePremiumGiveaway,
			BuyerUserID: owner.ID, Giveaway: premiumPurpose,
			Stars: 500, Currency: "XTR", Amount: 500,
		},
		Date: now + 10,
	})
	if err != nil {
		t.Fatalf("settle premium giveaway: %v", err)
	}
	if result.TransactionID == "" || result.ChannelSend.Message.ID <= 0 || result.ChannelSend.Event.PtsCount != 1 {
		t.Fatalf("premium giveaway settlement result = %+v", result)
	}
	replay, err := store.PurchaseStars(ctx, domain.StarsPurchaseRequest{
		StarsPurchaseForm: domain.StarsPurchaseForm{
			FormID: issued.FormID, Kind: domain.StarsPurchasePremiumGiveaway,
			BuyerUserID: owner.ID, Giveaway: premiumPurpose,
			Stars: 500, Currency: "XTR", Amount: 500,
		},
		Date: now + 10,
	})
	if err != nil || !replay.Duplicate || replay.TransactionID != result.TransactionID {
		t.Fatalf("premium giveaway replay = %+v err=%v", replay, err)
	}
}
