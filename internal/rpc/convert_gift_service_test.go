package rpc

// Раунд 55: проекция сервисных сообщений о выдаче Stars/TON в формат
// продуктивного сервера (crypto-пара TON + transaction_id) и медиа кубика
// Emoji Stake (game_outcome).

import (
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func TestTgMessageServiceActionGiftStarsProductionPricing(t *testing.T) {
	action := &domain.MessageGiftStarsAction{
		Currency:       "USD",
		Amount:         187,
		Stars:          125,
		CryptoCurrency: "TON",
		CryptoAmount:   626800000,
		TransactionID:  "stars_abc",
	}
	out := tgMessageServiceAction(domain.Message{
		OwnerUserID: 1001,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars, GiftStars: action}},
	})
	gift, ok := out.(*tg.MessageActionGiftStars)
	if !ok {
		t.Fatalf("action = %T, want *tg.MessageActionGiftStars", out)
	}
	if gift.Currency != "USD" || gift.Amount != 187 || gift.Stars != 125 {
		t.Fatalf("fiat/stars = %+v, want dump sample", gift)
	}
	currency, ok := gift.GetCryptoCurrency()
	if !ok || currency != "TON" {
		t.Fatalf("crypto_currency = %q ok=%v, want TON", currency, ok)
	}
	if amount, ok := gift.GetCryptoAmount(); !ok || amount != 626800000 {
		t.Fatalf("crypto_amount = %d ok=%v, want 626800000", amount, ok)
	}
	if tx, ok := gift.GetTransactionID(); !ok || tx != "stars_abc" {
		t.Fatalf("transaction_id = %q ok=%v", tx, ok)
	}
}

func TestTgMessageServiceActionGiftTonBindsTransaction(t *testing.T) {
	action := &domain.MessageGiftTonAction{
		Currency:       "USD",
		Amount:         298,
		CryptoCurrency: "TON",
		CryptoAmount:   1_000_000_000,
		TransactionID:  "ton_xyz",
	}
	out := tgMessageServiceAction(domain.Message{
		OwnerUserID: 1001,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftTon, GiftTon: action}},
	})
	gift, ok := out.(*tg.MessageActionGiftTon)
	if !ok {
		t.Fatalf("action = %T, want *tg.MessageActionGiftTon", out)
	}
	if gift.CryptoAmount != 1_000_000_000 || gift.Amount != 298 {
		t.Fatalf("ton gift = %+v", gift)
	}
	if tx, ok := gift.GetTransactionID(); !ok || tx != "ton_xyz" {
		t.Fatalf("transaction_id = %q ok=%v", tx, ok)
	}
}

func TestTgMessageMediaDiceGameOutcome(t *testing.T) {
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindDice, Dice: &domain.MessageDice{
		Emoticon:      "🎲",
		Value:         6,
		ServerSeed:    []byte{1, 2, 3},
		StakeNanoton:  100_000_000,
		PayoutNanoton: 300_000_000,
	}}
	out := tgMessageMedia(media)
	dice, ok := out.(*tg.MessageMediaDice)
	if !ok {
		t.Fatalf("media = %T, want *tg.MessageMediaDice", out)
	}
	if dice.Value != 6 || dice.Emoticon != "🎲" {
		t.Fatalf("dice = %+v", dice)
	}
	outcome, ok := dice.GetGameOutcome()
	if !ok {
		t.Fatalf("game_outcome flag not set")
	}
	if outcome.StakeTonAmount != 100_000_000 || outcome.TonAmount != 300_000_000 || len(outcome.Seed) != 3 {
		t.Fatalf("outcome = %+v", outcome)
	}
	// Обычный кубик: флаг game_outcome не выставляется.
	plain := tgMessageMedia(&domain.MessageMedia{Kind: domain.MessageMediaKindDice,
		Dice: &domain.MessageDice{Emoticon: "🎲", Value: 3}})
	plainDice := plain.(*tg.MessageMediaDice)
	if _, ok := plainDice.GetGameOutcome(); ok {
		t.Fatalf("plain dice must not carry game_outcome")
	}
}

// Раунд 56: выдача TON использует messageActionGiftStars с crypto-парой и
// stars=0 (заголовок клиента «[пользователь] отправил(а) Вам подарок
// стоимостью n TON (~ n $)»), а выдача Premium — messageActionGiftPremium
// с crypto-парой (flags.0) и days.
func TestTgMessageServiceActionGiftStarsZeroStarsTonGift(t *testing.T) {
	action := &domain.MessageGiftStarsAction{
		Currency:       "USD",
		Amount:         298,
		Stars:          0,
		CryptoCurrency: "TON",
		CryptoAmount:   1_000_000_000,
		TransactionID:  "ton_ledger_row",
	}
	out := tgMessageServiceAction(domain.Message{
		OwnerUserID: 1001,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars, GiftStars: action}},
	})
	gift, ok := out.(*tg.MessageActionGiftStars)
	if !ok {
		t.Fatalf("action = %T, want *tg.MessageActionGiftStars", out)
	}
	if gift.Stars != 0 {
		t.Fatalf("stars = %d, want 0 for pure TON gift", gift.Stars)
	}
	if currency, ok := gift.GetCryptoCurrency(); !ok || currency != "TON" {
		t.Fatalf("crypto_currency = %q ok=%v, want TON", currency, ok)
	}
	if amount, ok := gift.GetCryptoAmount(); !ok || amount != 1_000_000_000 {
		t.Fatalf("crypto_amount = %d ok=%v, want 1 TON", amount, ok)
	}
	// Получатель видит transaction_id.
	if tx, ok := gift.GetTransactionID(); !ok || tx != "ton_ledger_row" {
		t.Fatalf("receiver transaction_id = %q ok=%v, want ledger row id", tx, ok)
	}
	// Отправитель (Out=true) transaction_id не видит.
	out = tgMessageServiceAction(domain.Message{
		OwnerUserID: 1002,
		Out:         true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars, GiftStars: action}},
	})
	gift, ok = out.(*tg.MessageActionGiftStars)
	if !ok {
		t.Fatalf("sender action = %T, want *tg.MessageActionGiftStars", out)
	}
	if _, ok := gift.GetTransactionID(); ok {
		t.Fatalf("transaction_id must stay hidden from the sender view")
	}
	// Звёзды без crypto-пары по-прежнему обязательны.
	empty := tgMessageServiceAction(domain.Message{
		OwnerUserID: 1001,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars,
				GiftStars: &domain.MessageGiftStarsAction{Currency: "USD", Amount: 100, Stars: 0}}},
	})
	if _, ok := empty.(*tg.MessageActionEmpty); !ok {
		t.Fatalf("stars-less action without crypto pair = %T, want MessageActionEmpty", empty)
	}
}

func TestTgMessageServiceActionGiftPremiumCryptoPrice(t *testing.T) {
	action := &domain.MessageGiftPremiumAction{
		Currency:       "USD",
		Amount:         1121,
		Days:           90,
		CryptoCurrency: "TON",
		CryptoAmount:   3_760_800_000,
	}
	out := tgMessageServiceAction(domain.Message{
		OwnerUserID: 1001,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftPremium, GiftPremium: action}},
	})
	gift, ok := out.(*tg.MessageActionGiftPremium)
	if !ok {
		t.Fatalf("action = %T, want *tg.MessageActionGiftPremium", out)
	}
	if gift.Days != 90 || gift.Amount != 1121 {
		t.Fatalf("premium gift = %+v, want dump sample", gift)
	}
	if currency, ok := gift.GetCryptoCurrency(); !ok || currency != "TON" {
		t.Fatalf("crypto_currency = %q ok=%v, want TON", currency, ok)
	}
	if amount, ok := gift.GetCryptoAmount(); !ok || amount != 3_760_800_000 {
		t.Fatalf("crypto_amount = %d ok=%v", amount, ok)
	}
}
