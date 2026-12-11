package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"telesrv/internal/domain"
)

// TestChannelGiveawayLaunchCompletionPostgres прогоняет полный жизненный цикл
// Premium-розыгрыша: официальный запуск (launch-сервис → карточка months),
// завершение после until_date (победители без ботов/админов, призы
// messageActionGiftCode с ценой, результаты по WinnersVisible).
func TestChannelGiveawayLaunchCompletionPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	users := NewUserStore(pool)
	suffix := randomSuffix(t)
	owner, err := users.Create(ctx, domain.User{AccessHash: 94401, Phone: "+1665944" + suffix + "01", FirstName: "PremiumGiveawayOwner", CountryCode: "1"})
	if err != nil {
		t.Fatal(err)
	}
	winner, err := users.Create(ctx, domain.User{AccessHash: 94402, Phone: "+1665944" + suffix + "02", FirstName: "GiveawayWinner", CountryCode: "1"})
	if err != nil {
		t.Fatal(err)
	}
	bot, err := users.Create(ctx, domain.User{AccessHash: 94403, Phone: "+1665944" + suffix + "03", FirstName: "GiveawayBot", CountryCode: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET is_bot=true WHERE id=$1`, bot.ID); err != nil {
		t.Fatal(err)
	}
	channels := NewChannelStore(pool)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Premium Giveaway " + suffix, Megagroup: true,
		MemberUserIDs: []int64{winner.ID, bot.ID}, Date: 1_701_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	channelID := created.Channel.ID
	t.Cleanup(func() {
		pool.Exec(ctx, "DELETE FROM giveaway_launch_commands WHERE buyer_user_id=$1", owner.ID)
		pool.Exec(ctx, "DELETE FROM giveaway_launch_forms WHERE buyer_user_id=$1", owner.ID)
		pool.Exec(ctx, "DELETE FROM channel_giveaways WHERE channel_id=$1", channelID)
		pool.Exec(ctx, "DELETE FROM premium_entitlements WHERE user_id=$1", winner.ID)
		pool.Exec(ctx, `UPDATE users SET premium_expires_at=NULL, premium_updated_at=NULL WHERE id IN ($1,$2)`, winner.ID, owner.ID)
		pool.Exec(ctx, "DELETE FROM channels WHERE id=$1", channelID)
		pool.Exec(ctx, "DELETE FROM users WHERE id=ANY($1::bigint[])", []int64{owner.ID, winner.ID, bot.ID})
	})

	store := NewStarsPurchaseStore(pool, NewMessageStore(pool), channels)
	now := 1_701_000_100
	giveaway := domain.ChannelGiveaway{
		BuyerUserID: owner.ID, ChannelID: channelID, Kind: domain.ChannelGiveawayKindPremium,
		Months: 12, Quantity: 1, UntilDate: now + 3600, CreatedAt: now,
		WinnersVisible: true, PurposeCurrency: "USD", PurposeAmount: 9999,
		RandomID: 9441001,
	}
	campaign, launchSend, cardSend, err := store.LaunchGiveaway(ctx, giveaway)
	if err != nil {
		t.Fatalf("launch giveaway: %v", err)
	}
	if launchSend.Message.ID == 0 || launchSend.Message.ID >= cardSend.Message.ID {
		t.Fatalf("launch order: launch=%d card=%d (official sequence requires launch first)", launchSend.Message.ID, cardSend.Message.ID)
	}
	if launchSend.Message.Action == nil || launchSend.Message.Action.Type != domain.ChannelActionGiveawayLaunch {
		t.Fatalf("launch action=%+v", launchSend.Message.Action)
	}
	cardMedia := cardSend.Message.Media
	if cardMedia == nil || cardMedia.Giveaway == nil || cardMedia.Giveaway.Months != 12 || cardMedia.Giveaway.Stars != 0 {
		t.Fatalf("card media=%+v", cardMedia)
	}

	// Повтор того же запуска (тот же random_id) возвращает кампанию.
	replayed, _, _, err := store.LaunchGiveaway(ctx, giveaway)
	if err != nil || replayed.ID != campaign.ID {
		t.Fatalf("giveaway launch replay: campaign=%d err=%v", replayed.ID, err)
	}

	// Завершение до until_date — ничего не делает.
	if completions, err := store.CompleteDueChannelGiveaways(ctx, channelID, now+60); err != nil || len(completions) != 0 {
		t.Fatalf("early completion=%d err=%v", len(completions), err)
	}

	// Завершение после until_date: победитель — не бот, бот и админ исключены.
	completions, err := store.CompleteDueChannelGiveaways(ctx, channelID, now+7200)
	if err != nil {
		t.Fatalf("complete giveaways: %v", err)
	}
	if len(completions) != 1 {
		t.Fatalf("completions=%d, want 1", len(completions))
	}
	completion := completions[0]
	if len(completion.Winners) != 1 || completion.Winners[0] != winner.ID {
		t.Fatalf("winners=%v, want [%d] (bots/admins excluded)", completion.Winners, winner.ID)
	}
	if completion.UnclaimedCount != 0 {
		t.Fatalf("unclaimed=%d, want 0", completion.UnclaimedCount)
	}

	// Приз: entitlement source='giveaway' + продление premium_expires_at.
	var entitlements int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM premium_entitlements WHERE user_id=$1 AND source='giveaway' AND months=$2`,
		winner.ID, 12).Scan(&entitlements); err != nil || entitlements != 1 {
		t.Fatalf("winner entitlements=%d err=%v", entitlements, err)
	}
	var premiumUntil int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(EXTRACT(EPOCH FROM premium_expires_at)::bigint,0) FROM users WHERE id=$1`,
		winner.ID).Scan(&premiumUntil); err != nil || premiumUntil == 0 {
		t.Fatalf("winner premium until=%d err=%v", premiumUntil, err)
	}

	// Победителю ушло messageActionGiftCode (via_giveaway, цена из инвойса).
	var prizeMedia []byte
	var prizeSender int64
	if err := pool.QueryRow(ctx, `SELECT sender_user_id, media FROM private_messages
WHERE recipient_user_id=$1 AND sender_user_id=$2 ORDER BY id DESC LIMIT 1`,
		winner.ID, domain.OfficialSystemUserID).Scan(&prizeSender, &prizeMedia); err != nil {
		t.Fatalf("winner prize message: %v", err)
	}
	var prizeAction domain.MessageServiceAction
	if err := json.Unmarshal(prizeMedia, &struct {
		ServiceAction *domain.MessageServiceAction `json:"service_action"`
	}{&prizeAction}); err != nil || prizeAction.Kind != domain.MessageServiceActionGiftCode || prizeAction.GiftCode == nil {
		media := string(prizeMedia)
		t.Fatalf("prize media=%s decode=%v", media, err)
	}
	action := prizeAction.GiftCode
	if !action.ViaGiveaway || action.Days != 12*30 || action.Currency != "USD" || action.Amount != 9999 {
		t.Fatalf("giftcode action=%+v (prices are mandatory)", action)
	}

	// Результаты: winners_visible → карточка messageMediaGiveawayResults
	// с ответом на карточку запуска.
	results, err := channels.GetChannelByID(ctx, channelID)
	if err != nil {
		t.Fatal(err)
	}
	if results.TopMessageID == 0 {
		t.Fatalf("results message missing: top=%d", results.TopMessageID)
	}
	var resMedia []byte
	var resReplyTo sql.NullInt32
	if err := pool.QueryRow(ctx, `SELECT media, reply_to_msg_id FROM channel_messages
WHERE channel_id=$1 AND id=$2`, channelID, results.TopMessageID).Scan(&resMedia, &resReplyTo); err != nil {
		t.Fatalf("results message: %v", err)
	}
	var mediaSnapshot domain.MessageMedia
	if err := json.Unmarshal(resMedia, &mediaSnapshot); err != nil || mediaSnapshot.GiveawayResults == nil {
		t.Fatalf("results media=%s err=%v", string(resMedia), err)
	}
	res := mediaSnapshot.GiveawayResults
	if res.LaunchMsgID != cardSend.Message.ID || res.WinnersCount != 1 || len(res.Winners) != 1 ||
		res.Winners[0] != winner.ID || res.Months != 12 {
		t.Fatalf("results card=%+v", res)
	}
	if !resReplyTo.Valid || int(resReplyTo.Int32) != cardSend.Message.ID {
		t.Fatalf("results reply=%v, want reply to launch card %d", resReplyTo, cardSend.Message.ID)
	}

	// Повторная попытка завершения — no-op (кампания уже completed).
	if again, err := store.CompleteDueChannelGiveaways(ctx, channelID, now+7200); err != nil || len(again) != 0 {
		t.Fatalf("second completion=%d err=%v", len(again), err)
	}

	// getGiveawayInfo для карточки после завершения — PreparingResults.
	info, err := store.GetStarsGiveawayInfo(ctx, winner.ID, channelID, cardSend.Message.ID, now+7200)
	if err != nil || !info.PreparingResults {
		t.Fatalf("completed giveaway info=%+v err=%v", info, err)
	}
}
