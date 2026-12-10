package rpc

import (
        "testing"

        "github.com/iamxvbaba/td/tg"

        "telesrv/internal/domain"
)

// TestPremiumGiftStickerMonths locks the round-64 semantics: the service
// message and payments.checkedGiftCode carry the EXACT subscription length
// (days = months*30, no band snapping). The client derives the gift-box
// variant itself: 1-5 months green (emoji «2»), 6-11 blue («3»), 12+ red («4»).
// The former normalization (7-11 → 6, 12+ → 12) rendered wrong durations in
// both the service message and the giftcode link view.
func TestPremiumGiftStickerMonths(t *testing.T) {
        cases := []struct {
                months int
                want   int
        }{
                {0, 1}, {1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5},
                {6, 6}, {7, 7}, {8, 8}, {9, 9}, {10, 10}, {11, 11},
                {12, 12}, {13, 13}, {18, 18}, {120, 120},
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

// TestParseServiceAccountRound60Syntax locks the round-60/61 premium command
// additions to the 777000 command surface: is_giftcode flag and @username
// references. The base syntax tests live in service_account_commands_test.go.
func TestParseServiceAccountRound60Syntax(t *testing.T) {
        // Полный синтаксис premium с is_giftcode (раунд 60).
        cmd, ok := parseServiceAccountCommand("/premium 9 @alice @bob true")
        if !ok {
                t.Fatalf("full /premium syntax must parse")
        }
        if cmd.Months != 9 || cmd.Recipient.Username != "alice" || cmd.Sender.Username != "bob" || !cmd.IsGiftcode {
                t.Fatalf("unexpected /premium args: %+v", cmd)
        }
        // Легаси-синтаксис раунда 55 (user: refs, без is_giftcode).
        cmd, ok = parseServiceAccountCommand("/premium 3 user:100100 user:111222")
        if !ok {
                t.Fatalf("legacy user: refs must parse")
        }
        if cmd.Months != 3 || cmd.Recipient.Peer.ID != 100100 || cmd.Sender.Peer.ID != 111222 || cmd.IsGiftcode {
                t.Fatalf("unexpected legacy /premium args: %+v", cmd)
        }
        // is_giftcode вместо sender (sender = 777000).
        cmd, ok = parseServiceAccountCommand("/premium 3 user:100100 true")
        if !ok || !cmd.IsGiftcode || cmd.Sender.Peer.ID != 0 {
                t.Fatalf("is_giftcode without sender must parse: ok=%v cmd=%+v", ok, cmd)
        }
        // Канальный получатель stars и «me» (позиция получателя).
        if cmd, ok = parseServiceAccountCommand("/stars 500 channel:2"); !ok || cmd.Stars != 500 || cmd.Recipient.Peer.ID != 2 {
                t.Fatalf("/stars channel recipient must parse: ok=%v cmd=%+v", ok, cmd)
        }
        if cmd, ok = parseServiceAccountCommand("/premium 4 me user:777000"); !ok || !cmd.Recipient.Me || cmd.Sender.Peer.ID != 777000 {
                t.Fatalf("me recipient with explicit sender must parse: ok=%v cmd=%+v", ok, cmd)
        }
        if cmd, ok = parseServiceAccountCommand("/ton 1.0005 100100"); !ok || cmd.Nanoton != 1_000_500_000 {
                t.Fatalf("/ton bare-id recipient must parse: ok=%v cmd=%+v", ok, cmd)
        }
        // Мусор и недопустимые формы — «не команда» (тихо).
        for _, garbage := range []string{
                "/premium 0 alice bob",
                "/premium 3 alice bob true extra",
                "/premium 3 user:100100 true false",
                "/stars 500 channel:2 user:1 channel:3",
                "/ton 0.5",
                "/unknown 1 user:1",
                "just text",
        } {
                if _, ok := parseServiceAccountCommand(garbage); ok {
                        t.Fatalf("garbage %q must not parse as a command", garbage)
                }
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
