package admin

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

// Раунд 54: расширенная административная выдача (TON/звёзды пользователю,
// боту, каналу и мегагруппе) с сервисным сообщением 777000 и опциональным
// комментарием транзакции. Легаси-вызов (пустые новые поля) сохраняет
// прежний контракт: reason=adjust, описание=Reason, без сервисных сообщений.

type fakeBalanceGrants struct {
	tonCalls        int
	channelStars    int
	channelTon      int
	lastUserID      int64
	lastChannelID   int64
	lastAmount      int64
	lastReason      domain.StarsTransactionReason
	lastPeer        domain.Peer
	lastTitle       string
	lastDescription string
	tonBalance      int64
}

func (f *fakeBalanceGrants) AdminCreditTon(_ context.Context, userID, amount int64,
	reason domain.StarsTransactionReason, peer domain.Peer, _ int, title, desc string) (int64, error) {
	f.tonCalls++
	f.lastUserID, f.lastAmount, f.lastReason, f.lastPeer, f.lastTitle, f.lastDescription = userID, amount, reason, peer, title, desc
	f.tonBalance += amount
	return f.tonBalance, nil
}

func (f *fakeBalanceGrants) AdminCreditChannelStars(_ context.Context, channelID, amount int64,
	reason domain.StarsTransactionReason, peer domain.Peer, _ int, title, desc string) (int64, error) {
	f.channelStars++
	f.lastChannelID, f.lastAmount, f.lastReason, f.lastPeer, f.lastTitle, f.lastDescription = channelID, amount, reason, peer, title, desc
	return amount, nil
}

func (f *fakeBalanceGrants) AdminCreditChannelTon(_ context.Context, channelID, amount int64,
	reason domain.StarsTransactionReason, peer domain.Peer, _ int, title, desc string) (int64, error) {
	f.channelTon++
	f.lastChannelID, f.lastAmount, f.lastReason, f.lastPeer, f.lastTitle, f.lastDescription = channelID, amount, reason, peer, title, desc
	return amount, nil
}

type fakeGiftMessages struct {
	starsMessages []domain.MessageGiftStarsAction
	tonMessages   []domain.MessageGiftTonAction
	lastKeys      []string
}

func (f *fakeGiftMessages) SendSystemGiftStarsServiceMessage(_ context.Context, _ int64, grantKey string, action domain.MessageGiftStarsAction, _ int) error {
	f.starsMessages = append(f.starsMessages, action)
	f.lastKeys = append(f.lastKeys, grantKey)
	return nil
}

func (f *fakeGiftMessages) SendSystemGiftTonServiceMessage(_ context.Context, _ int64, grantKey string, action domain.MessageGiftTonAction, _ int) error {
	f.tonMessages = append(f.tonMessages, action)
	f.lastKeys = append(f.lastKeys, grantKey)
	return nil
}

type fakeChannelGifts struct {
	messages []domain.ChannelMessageAction
}

func (f *fakeChannelGifts) AppendGiftServiceMessage(_ context.Context, _, _ int64, _ int, action domain.ChannelMessageAction) (domain.SendChannelMessageResult, error) {
	f.messages = append(f.messages, action)
	return domain.SendChannelMessageResult{}, nil
}

func TestGrantBalanceTonUserWithServiceMessage(t *testing.T) {
	ctx := context.Background()
	users := &fakeUsersService{users: map[int64]domain.User{
		1001: {ID: 1001, Phone: "1001", Username: "alice", FirstName: "Alice"},
	}}
	grants := &fakeBalanceGrants{}
	gifts := &fakeGiftMessages{}
	svc := NewService(Dependencies{
		Commands:      newMemoryCommandRepo(),
		Users:         users,
		BalanceGrants: grants,
		GiftMessages:  gifts,
		StarsNotifier: &fakeStarsNotifier{},
		Now:           fixedNow,
	})

	// TON: 1.5 TON = 1_500_000_000 нанотонов, тип «Fragment».
	exec, err := svc.GrantStars(ctx, GrantStarsRequest{
		CommandMeta:     CommandMeta{CommandID: "ton-1", Actor: "ops", Reason: "ton grant"},
		UserID:          1001,
		Amount:          1_500_000_000,
		Currency:        "ton",
		TransactionType: "fragment",
		Comment:         "manual top-up",
	})
	if err != nil {
		t.Fatalf("ton grant: %v", err)
	}
	if exec.Status != string(domain.AdminCommandCompleted) || grants.tonCalls != 1 {
		t.Fatalf("exec=%+v tonCalls=%d", exec, grants.tonCalls)
	}
	if grants.lastUserID != 1001 || grants.lastAmount != 1_500_000_000 || grants.lastReason != domain.StarsReasonTopup || grants.lastPeer != (domain.Peer{}) {
		t.Fatalf("ledger row = user %d amount %d reason %s peer %+v", grants.lastUserID, grants.lastAmount, grants.lastReason, grants.lastPeer)
	}
	if grants.lastDescription != "manual top-up" || grants.lastTitle != "" {
		t.Fatalf("description=%q title=%q, want comment-only projection", grants.lastDescription, grants.lastTitle)
	}
	if len(gifts.tonMessages) != 1 {
		t.Fatalf("ton service messages = %d, want 1", len(gifts.tonMessages))
	}
	msg := gifts.tonMessages[0]
	if msg.CryptoCurrency != "TON" || msg.CryptoAmount != 1_500_000_000 || msg.Currency != "USD" || msg.Amount <= 0 {
		t.Fatalf("ton action = %+v, want crypto TON + usd equivalent", msg)
	}
	if len(gifts.lastKeys) != 1 || gifts.lastKeys[0] != "ton-1" {
		t.Fatalf("grant keys = %v, want command id", gifts.lastKeys)
	}
}

func TestGrantBalanceTelegramTypeUses777000Peer(t *testing.T) {
	ctx := context.Background()
	users := &fakeUsersService{users: map[int64]domain.User{
		1001: {ID: 1001, Phone: "1001", Username: "alice", FirstName: "Alice"},
	}}
	grants := &fakeBalanceGrants{}
	gifts := &fakeGiftMessages{}
	stars := &fakeStarsService{}
	svc := NewService(Dependencies{
		Commands:      newMemoryCommandRepo(),
		Users:         users,
		Stars:         stars,
		BalanceGrants: grants,
		GiftMessages:  gifts,
		Now:           fixedNow,
	})
	if _, err := svc.GrantStars(ctx, GrantStarsRequest{
		CommandMeta:     CommandMeta{CommandID: "tg-1", Actor: "ops", Reason: "gift"},
		UserID:          1001,
		Amount:          500,
		Currency:        "stars",
		TransactionType: "telegram",
	}); err != nil {
		t.Fatalf("stars telegram grant: %v", err)
	}
	// «Неизвестный пользователь»: peer = 777000, reason остаётся adjust.
	if stars.lastPeer != (domain.Peer{Type: domain.PeerTypeUser, ID: domain.OfficialSystemUserID}) {
		t.Fatalf("peer = %+v, want 777000 user peer", stars.lastPeer)
	}
	if stars.lastReason != domain.StarsReasonAdjust {
		t.Fatalf("reason = %s, want adjust", stars.lastReason)
	}
	if len(gifts.starsMessages) != 1 || gifts.starsMessages[0].Currency != "XTR" || gifts.starsMessages[0].Stars != 500 {
		t.Fatalf("stars action = %+v, want XTR/500", gifts.starsMessages)
	}
}

func TestGrantBalanceChannelLedger(t *testing.T) {
	ctx := context.Background()
	channels := &fakeChannelsService{channels: map[int64]domain.Channel{
		5001: {ID: 5001, Title: "News", Broadcast: true},
	}}
	grants := &fakeBalanceGrants{}
	channelGifts := &fakeChannelGifts{}
	svc := NewService(Dependencies{
		Commands:      newMemoryCommandRepo(),
		Channels:      channels,
		BalanceGrants: grants,
		ChannelGifts:  channelGifts,
		Now:           fixedNow,
	})
	exec, err := svc.GrantStars(ctx, GrantStarsRequest{
		CommandMeta:     CommandMeta{CommandID: "ch-1", Actor: "ops", Reason: "channel grant"},
		Amount:          250,
		Currency:        "stars",
		TransactionType: "ads",
		ChannelID:       5001,
	})
	if err != nil {
		t.Fatalf("channel grant: %v", err)
	}
	if exec.Status != string(domain.AdminCommandCompleted) || grants.channelStars != 1 || grants.lastChannelID != 5001 {
		t.Fatalf("exec=%+v channelStars=%d channel=%d", exec, grants.channelStars, grants.lastChannelID)
	}
	if grants.lastReason != domain.StarsReasonAds {
		t.Fatalf("reason = %s, want ads", grants.lastReason)
	}
	if len(channelGifts.messages) != 1 || channelGifts.messages[0].Type != domain.ChannelActionGiftStars {
		t.Fatalf("channel service messages = %+v, want gift_stars", channelGifts.messages)
	}
}

func TestGrantBalanceLegacyRequestUnchanged(t *testing.T) {
	ctx := context.Background()
	users := &fakeUsersService{users: map[int64]domain.User{
		1001: {ID: 1001, Phone: "1001", Username: "alice", FirstName: "Alice"},
	}}
	stars := &fakeStarsService{balances: map[int64]domain.StarsBalance{
		1001: {UserID: 1001, Balance: 1000, Granted: true},
	}}
	notifier := &fakeStarsNotifier{}
	gifts := &fakeGiftMessages{}
	svc := NewService(Dependencies{
		Commands:      newMemoryCommandRepo(),
		Users:         users,
		Stars:         stars,
		StarsNotifier: notifier,
		GiftMessages:  gifts,
		Now:           fixedNow,
	})
	if _, err := svc.GrantStars(ctx, GrantStarsRequest{
		CommandMeta: CommandMeta{CommandID: "legacy-1", Actor: "ops", Reason: "audit reason"},
		UserID:      1001,
		Amount:      250,
	}); err != nil {
		t.Fatalf("legacy grant: %v", err)
	}
	// Легаси: reason=adjust, описание=Reason, сервисных сообщений нет.
	if stars.lastReason != domain.StarsReasonAdjust || stars.lastDesc != "audit reason" || stars.lastTitle != "Admin Stars grant" {
		t.Fatalf("legacy credit = reason %s desc %q title %q", stars.lastReason, stars.lastDesc, stars.lastTitle)
	}
	if len(gifts.starsMessages) != 0 || len(gifts.tonMessages) != 0 {
		t.Fatalf("legacy grant sent service messages: %+v/%+v", gifts.starsMessages, gifts.tonMessages)
	}
}
