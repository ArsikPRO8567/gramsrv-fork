package rpc

import (
        "context"
        "fmt"
        "strconv"
        "strings"

        "go.uber.org/zap"

        "telesrv/internal/domain"
)

// premiumCommandPrefix is the only command the 777000 service chat accepts.
const premiumCommandPrefix = "/premium"

// maxPremiumCommandMonths bounds the /premium months argument; entitlements
// keep the domain cap, but the command surface refuses absurd requests early.
const maxPremiumCommandMonths = domain.MaxPremiumPlanMonths

// maybeProcessPremiumCommand reacts to `/premium ...` messages sent to the
// official 777000 service account. The issuing message itself is stored by the
// ordinary private-send path first; this hook runs after that commit so the
// client-facing send flow is untouched, then the operator command executes
// out-of-band: 777000 replies with the outcome, and the recipient gets the
// gift (service message) or the gift code (messageActionGiftCode slug).
//
// Syntax: /premium {months} {recipient} {sender} [is_giftcode: true|false].
// Recipient and sender accept @username, a numeric user id, or "telesrv"/
// "777000" for the official sender. Only support-flagged accounts (server
// operators) may issue the command; every attempt gets a 777000 reply.
func (r *Router) maybeProcessPremiumCommand(ctx context.Context, issuerID int64, peer domain.Peer, randomID int64, message string) {
        if r == nil || peer.Type != domain.PeerTypeUser || peer.ID != domain.OfficialSystemUserID {
                return
        }
        text := strings.TrimSpace(message)
        if !strings.HasPrefix(text, premiumCommandPrefix) {
                return
        }
        // Never let slow operator work block or fail the send RPC that already
        // committed the command message.
        cmdCtx := context.WithoutCancel(ctx)
        go r.processPremiumCommand(cmdCtx, issuerID, randomID, text)
}

// processPremiumCommand executes one /premium command and answers through the
// 777000 chat. All errors become chat replies instead of RPC failures.
func (r *Router) processPremiumCommand(ctx context.Context, issuerID int64, randomID int64, text string) {
        defer func() {
                if rec := recover(); rec != nil {
                        r.log.Error("premium command panicked", zap.Any("panic", rec))
                }
        }()
        reply := func(body string) {
                r.premiumCommandReply(ctx, issuerID, randomID, body)
        }
        if r.deps.Premium == nil || r.deps.Messages == nil || r.deps.Users == nil {
                reply("Premium service is not configured.")
                return
        }
        issuer, err := r.deps.Users.Self(ctx, issuerID)
        if err != nil {
                reply("The issuing account could not be resolved.")
                return
        }
        if !issuer.Support {
                reply("Only server operators (support-flagged accounts) may issue /premium.")
                return
        }

        args, err := parsePremiumCommandArgs(text)
        if err != nil {
                reply(err.Error())
                return
        }

        recipient, err := r.premiumCommandUser(ctx, issuerID, args.recipient)
        if err != nil {
                reply(fmt.Sprintf("Recipient is invalid: %v", err))
                return
        }
        if recipient.Bot || domain.IsSystemUserID(recipient.ID) {
                reply("Bots and service accounts cannot receive Premium gifts.")
                return
        }
        senderID := domain.OfficialSystemUserID
        senderLabel := "telesrv"
        if !premiumCommandIsOfficialSender(args.sender) {
                sender, err := r.premiumCommandUser(ctx, issuerID, args.sender)
                if err != nil {
                        reply(fmt.Sprintf("Sender is invalid: %v", err))
                        return
                }
                if sender.Bot {
                        reply("Bots cannot be the gift sender.")
                        return
                }
                senderID = sender.ID
                senderLabel = premiumCommandLabel(sender)
        }

        now := int(r.clock.Now().Unix())
        commandKey := fmt.Sprintf("premiumcmd:%d:%d", issuerID, randomID)
        months := args.months
        durationDays := months * 30
        if plan, planErr := r.deps.Premium.Plan(ctx, months); planErr == nil && plan.DurationDays > 0 {
                durationDays = plan.DurationDays
        }

        if !args.isGiftcode {
                if _, _, err := r.deps.Premium.Grant(ctx, domain.PremiumAdminGrantRequest{
                        UserID: recipient.ID, ActorUserID: issuerID, Months: months,
                        DurationDays: durationDays, Date: now,
                        Reason: fmt.Sprintf("/premium command by %s", premiumCommandLabel(issuer)),
                        CommandKey: commandKey,
                }); err != nil {
                        reply(fmt.Sprintf("Premium grant failed: %v", err))
                        return
                }
                if err := r.sendPremiumGiftServiceMessage(ctx, senderID, recipient.ID, randomID, now, durationDays, "", commandKey); err != nil {
                        reply(fmt.Sprintf("Premium granted, but the service message failed: %v", err))
                        return
                }
                reply(fmt.Sprintf("Premium granted: %d month(s) for %s, sender %s.", months, premiumCommandLabel(recipient), senderLabel))
                return
        }

        code, err := r.deps.Premium.CreateGiftCode(ctx, domain.PremiumGiftCodeCreateRequest{
                Months: months, DurationDays: durationDays, CreatedBy: issuerID,
                ActorUserID: issuerID, Date: now, CommandKey: commandKey,
                Reason: fmt.Sprintf("/premium is_giftcode command by %s", premiumCommandLabel(issuer)),
                FromPeerType: domain.PremiumPeerUser, FromPeerID: senderID,
                ToPeerType:   domain.PremiumPeerUser, ToPeerID: recipient.ID,
        })
        if err != nil {
                reply(fmt.Sprintf("Gift code creation failed: %v", err))
                return
        }
        if err := r.sendPremiumGiftServiceMessage(ctx, senderID, recipient.ID, randomID, now, durationDays, code.Slug, commandKey); err != nil {
                reply(fmt.Sprintf("Gift code created (%s), but the service message failed: %v", code.Slug, err))
                return
        }
        reply(fmt.Sprintf("Gift code created: %d month(s) for %s, sender %s, slug %s. The recipient can redeem it via payments.applyGiftCode or forward the service message to someone else.",
                months, premiumCommandLabel(recipient), senderLabel, code.Slug))
}

// premiumCommandArgs is the parsed /premium payload.
type premiumCommandArgs struct {
        months      int
        recipient   string
        sender      string
        isGiftcode  bool
}

// parsePremiumCommandArgs enforces the documented syntax:
// /premium {months} {recipient} {sender} [is_giftcode].
func parsePremiumCommandArgs(text string) (premiumCommandArgs, error) {
        fields := strings.Fields(text)
        if len(fields) < 4 {
                return premiumCommandArgs{}, fmt.Errorf("expected /premium {months} {recipient} {sender} [is_giftcode: true|false]")
        }
        months, err := strconv.Atoi(fields[1])
        if err != nil || months <= 0 || months > maxPremiumCommandMonths {
                return premiumCommandArgs{}, fmt.Errorf("months must be an integer between 1 and %d", maxPremiumCommandMonths)
        }
        out := premiumCommandArgs{months: months, recipient: fields[2], sender: fields[3]}
        if len(fields) >= 5 {
                switch strings.ToLower(fields[4]) {
                case "true":
                        out.isGiftcode = true
                case "false":
                        out.isGiftcode = false
                default:
                        return premiumCommandArgs{}, fmt.Errorf("is_giftcode must be true or false")
                }
        }
        return out, nil
}

// premiumCommandIsOfficialSender accepts the well-known spellings of the
// official sender so operators can leave the gift on 777000's behalf.
func premiumCommandIsOfficialSender(sender string) bool {
        switch strings.ToLower(strings.TrimSpace(sender)) {
        case "777000", "telesrv", "official":
                return true
        }
        return false
}

// premiumCommandUser resolves one @username/numeric-id argument.
func (r *Router) premiumCommandUser(ctx context.Context, issuerID int64, ref string) (domain.User, error) {
        ref = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
        if ref == "" {
                return domain.User{}, fmt.Errorf("empty reference")
        }
        if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
                if id <= 0 {
                        return domain.User{}, fmt.Errorf("non-positive id")
                }
                user, found, err := r.deps.Users.ByID(ctx, issuerID, id)
                if err != nil {
                        return domain.User{}, err
                }
                if !found {
                        return domain.User{}, fmt.Errorf("user %d not found", id)
                }
                return user, nil
        }
        identity, ok := r.deps.Users.(userIdentityResolver)
        if !ok {
                return domain.User{}, fmt.Errorf("username lookup is unavailable")
        }
        user, found, err := identity.ResolveUsername(ctx, issuerID, ref)
        if err != nil {
                return domain.User{}, err
        }
        if !found {
                return domain.User{}, fmt.Errorf("username @%s not found", ref)
        }
        return user, nil
}

// userIdentityResolver mirrors UserIdentityService.ResolveUsername.
type userIdentityResolver interface {
        ResolveUsername(ctx context.Context, currentUserID int64, username string) (domain.User, bool, error)
}

// premiumCommandLabel renders a stable user label for operator replies.
func premiumCommandLabel(user domain.User) string {
        if user.Username != "" {
                return "@" + user.Username
        }
        return strconv.FormatInt(user.ID, 10)
}

// sendPremiumGiftServiceMessage delivers the gift-side service message from
// the sender to the recipient. With an empty slug this is
// messageActionGiftPremium (direct grant); with a slug it is
// messageActionGiftCode (redeemable code). Раунд 64: days — точная
// длительность (месяцы×30 или дни плана), без диапазонной нормализации:
// клиент рисует и текст («7 месяцев»), и вариант подарка (1-5 зелёный,
// 6-11 синий, 12+ красный).
func (r *Router) sendPremiumGiftServiceMessage(ctx context.Context, senderID, recipientID, randomID int64, now int, days int, slug, commandKey string) error {
        amount, currency := int64(1), domain.PremiumCurrencyStars
        if r.deps.Premium != nil {
                if plan, err := r.deps.Premium.Plan(ctx, days/30); err == nil {
                        if plan.AmountStars > 0 {
                                amount, currency = plan.AmountStars, domain.PremiumCurrencyStars
                        } else if plan.FiatCurrency != "" && plan.FiatAmount > 0 {
                                amount, currency = plan.FiatAmount, plan.FiatCurrency
                        }
                }
        }
        action := &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftPremium,
                GiftPremium: &domain.MessageGiftPremiumAction{
                        Currency: currency, Amount: amount,
                        Days: days,
                }}
        if slug != "" {
                action = &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftCode,
                        GiftCode: &domain.MessageGiftCodeAction{
                                Days: days,
                                Slug: slug,
                        }}
        }
        _, err := r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                SenderUserID:    senderID,
                RecipientUserID: recipientID,
                RandomID:        premiumCommandServiceRandomID(randomID, recipientID, slug != ""),
                Date:            now,
                OriginUserID:    senderID,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: action},
        })
        return err
}

// premiumCommandServiceRandomID derives a stable per-delivery random_id so
// retries of the same command cannot double-send the service message.
func premiumCommandServiceRandomID(commandRandomID, recipientID int64, giftcode bool) int64 {
        fingerprint := int64(0)
        for _, b := range []byte{byte(commandRandomID >> 56), byte(commandRandomID >> 48), byte(commandRandomID >> 40), byte(commandRandomID >> 32),
                byte(commandRandomID >> 24), byte(commandRandomID >> 16), byte(commandRandomID >> 8), byte(commandRandomID),
                byte(recipientID >> 24), byte(recipientID >> 16), byte(recipientID >> 8), byte(recipientID)} {
                fingerprint = fingerprint*31 + int64(b)
        }
        if giftcode {
                fingerprint++
        }
        return fingerprint ^ (1 << 62)
}

// premiumCommandReply answers the operator through the 777000 chat.
func (r *Router) premiumCommandReply(ctx context.Context, issuerID, randomID int64, body string) {
        if r.deps.Messages == nil || body == "" {
                return
        }
        date := int(r.clock.Now().Unix())
        _, err := r.deps.Messages.SendPrivateText(ctx, domain.OfficialSystemUserID, domain.SendPrivateTextRequest{
                SenderUserID:    domain.OfficialSystemUserID,
                RecipientUserID: issuerID,
                RandomID:        premiumCommandReplyRandomID(randomID, body),
                Date:            date,
                OriginUserID:    domain.OfficialSystemUserID,
                Message:         body,
        })
        if err != nil {
                r.log.Error("premium command reply failed",
                        zap.Int64("user_id", issuerID), zap.Error(err))
        }
}

// premiumCommandReplyRandomID keeps replies idempotent across command retries.
func premiumCommandReplyRandomID(commandRandomID int64, body string) int64 {
        fingerprint := int64(1469598103934665603)
        for _, b := range []byte(body) {
                fingerprint = (fingerprint ^ int64(b)) * 1099511628211
        }
        return (fingerprint ^ commandRandomID) & (1<<62 - 1)
}
