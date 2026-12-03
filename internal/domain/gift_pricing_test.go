package domain

// Раунд 55: ценообразование сервисных сообщений по эталонному дампу
// продуктивного сервера (125 звёзд → USD 187 центов / TON 626800000).

import "testing"

func TestGiftStarsPricingMatchesProductionDump(t *testing.T) {
	const stars = 125
	crypto := GiftStarsCryptoAmount(stars)
	if crypto != 626800000 {
		t.Fatalf("crypto = %d, want 626800000 (production dump)", crypto)
	}
	if usd := GiftTonUsdCents(crypto); usd != 187 {
		t.Fatalf("usd cents = %d, want 187 (production dump)", usd)
	}
}

func TestGiftTonUsdCents(t *testing.T) {
	cases := []struct {
		nanoton int64
		want    int64
	}{
		{1_000_000_000, 298},      // 1 TON = $2.98
		{626_800_000, 187},        // эталон дампа
		{10_000_000, 3},           // 0.01 TON → $0.03
		{100_000_000_000_000, 29_800_000}, // 100000 TON
		{0, 0},
		{-5, 0},
	}
	for _, c := range cases {
		if got := GiftTonUsdCents(c.nanoton); got != c.want {
			t.Fatalf("GiftTonUsdCents(%d) = %d, want %d", c.nanoton, got, c.want)
		}
	}
}

func TestDiceStakePayout(t *testing.T) {
	params := DiceStakeParams()
	// Round 56: exactly 7 values, as the original server's payout table
	// (x0, x0.3, x0.6, x1.3, x1.6, x2.0 and the display-only x7.0 triple);
	// the client sheet renders the table only when params.size() == 7.
	if len(params) != 7 {
		t.Fatalf("params = %v, want 7 values", params)
	}
	const stake = 100_000_000 // 0.1 TON
	cases := map[int]int64{1: 0, 2: 30_000_000, 3: 60_000_000, 4: 130_000_000, 5: 160_000_000, 6: 200_000_000}
	for value, want := range cases {
		if got := DiceStakePayout(stake, value); got != want {
			t.Fatalf("payout(value=%d) = %d, want %d", value, got, want)
		}
	}
	if got := DiceStakePayout(0, 6); got != 0 {
		t.Fatalf("payout(zero stake) = %d", got)
	}
	if got := DiceStakePayout(stake, 7); got != 0 {
		t.Fatalf("payout(value=7) = %d, want 0", got)
	}
}
