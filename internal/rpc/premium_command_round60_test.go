package rpc

import (
        "testing"

        "github.com/iamxvbaba/td/tg"

        "telesrv/internal/domain"
)

// TestPremiumGiftStickerMonths locks the gift-box color bands required by the
// /premium service messages: 1-5 months render green (1..5), 6-11 render blue
// (the 6-month box), 12+ render red (the 12-month box). Client sticker sets
// only carry boxes for months 1..6 and 12; every other value falls back to the
// green variant, so the server projects the nearest value in the same band.
func TestPremiumGiftStickerMonths(t *testing.T) {
        cases := []struct {
                months int
                want   int
        }{
                {0, 1}, {1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5},
                {6, 6}, {7, 6}, {8, 6}, {9, 6}, {10, 6}, {11, 6},
                {12, 12}, {13, 12}, {18, 12}, {120, 12},
        }
        for _, c := range cases {
                if got := domain.PremiumGiftStickerMonths(c.months); got != c.want {
                        t.Fatalf("PremiumGiftStickerMonths(%d) = %d, want %d", c.months, got, c.want)
                }
                if got := domain.PremiumGiftStickerDays(c.months); got != c.want*30 {
                        t.Fatalf("PremiumGiftStickerDays(%d) = %d, want %d", c.months, got, c.want*30)
                }
        }
}

// TestParsePremiumCommandArgs locks the documented command syntax:
// /premium {months} {recipient} {sender} [is_giftcode: true|false].
func TestParsePremiumCommandArgs(t *testing.T) {
        args, err := parsePremiumCommandArgs("/premium 9 @alice @bob true")
        if err != nil {
                t.Fatalf("valid command rejected: %v", err)
        }
        if args.months != 9 || args.recipient != "@alice" || args.sender != "@bob" || !args.isGiftcode {
                t.Fatalf("unexpected args: %+v", args)
        }
        args, err = parsePremiumCommandArgs("/premium 3 alice bob")
        if err != nil {
                t.Fatalf("command without is_giftcode rejected: %v", err)
        }
        if args.isGiftcode {
                t.Fatalf("is_giftcode must default to false")
        }
        if _, err := parsePremiumCommandArgs("/premium 3 alice"); err == nil {
                t.Fatalf("missing sender must be rejected")
        }
        if _, err := parsePremiumCommandArgs("/premium 0 alice bob"); err == nil {
                t.Fatalf("zero months must be rejected")
        }
        if _, err := parsePremiumCommandArgs("/premium 3 alice bob maybe"); err == nil {
                t.Fatalf("non-boolean is_giftcode must be rejected")
        }
}

// TestPremiumCommandIsOfficialSender checks the official-sender spellings.
func TestPremiumCommandIsOfficialSender(t *testing.T) {
        for _, ref := range []string{"777000", "telesrv", "official", "TELESRV"} {
                if !premiumCommandIsOfficialSender(ref) {
                        t.Fatalf("sender %q should resolve to the official account", ref)
                }
        }
        if premiumCommandIsOfficialSender("@someone") {
                t.Fatalf("arbitrary usernames must not resolve to the official account")
        }
}

// TestTgPrepaidGiveaways verifies the two official constructors: premium rows
// render prepaidGiveaway (months), stars rows render prepaidStarsGiveaway
// (stars + boosts) — the shapes shown in the boosts tab of channel statistics.
func TestTgPrepaidGiveaways(t *testing.T) {
        rows := []domain.ChannelPrepaidGiveaway{
                {GiveawayID: 11, ChannelID: 300, Kind: domain.PrepaidGiveawayPremium, Months: 9, Quantity: 5, CreatedAt: 1700000000},
                {GiveawayID: 12, ChannelID: 300, Kind: domain.PrepaidGiveawayStars, Stars: 2500, Quantity: 3, Boosts: 10, CreatedAt: 1700000100},
                {GiveawayID: 13, ChannelID: 300, Kind: domain.PrepaidGiveawayPremium, Months: 6, Quantity: 2, CreatedAt: 1700000200, Status: domain.PrepaidGiveawayLaunched},
        }
        out := tgPrepaidGiveaways(rows)
        if len(out) != 3 {
                t.Fatalf("expected 3 constructors, got %d", len(out))
        }
        premium, ok := out[0].(*tg.PrepaidGiveaway)
        if !ok || premium.ID != 11 || premium.Months != 9 || premium.Quantity != 5 {
                t.Fatalf("premium constructor mismatch: %+v", out[0])
        }
        stars, ok := out[1].(*tg.PrepaidStarsGiveaway)
        if !ok || stars.ID != 12 || stars.Stars != 2500 || stars.Quantity != 3 || stars.Boosts != 10 {
                t.Fatalf("stars constructor mismatch: %+v", out[1])
        }
        third, ok := out[2].(*tg.PrepaidGiveaway)
        if !ok || third.ID != 13 {
                t.Fatalf("third constructor mismatch: %+v", out[2])
        }
        if tgPrepaidGiveaways(nil) != nil {
                t.Fatalf("empty list must project nil")
        }
}

// TestAdaptStatsBoostsRewriteIDs pins the wire IDs the rewrite depends on.
func TestAdaptStatsBoostsRewriteIDs(t *testing.T) {
        if statsGetBoostsStatusWireID != 0x693cd016 {
                t.Fatalf("stats.getBoostsStatus wire id drifted: %#x", statsGetBoostsStatusWireID)
        }
        if statsGetBoostsListWireID != 0x0e8ffc98 {
                t.Fatalf("stats.getBoostsList wire id drifted: %#x", statsGetBoostsListWireID)
        }
        if tg.PremiumGetBoostsStatusRequestTypeID != 0x042f1f61 {
                t.Fatalf("premium.getBoostsStatus canonical id drifted: %#x", tg.PremiumGetBoostsStatusRequestTypeID)
        }
        if tg.PremiumGetBoostsListRequestTypeID != 0x60f67660 {
                t.Fatalf("premium.getBoostsList canonical id drifted: %#x", tg.PremiumGetBoostsListRequestTypeID)
        }
}
