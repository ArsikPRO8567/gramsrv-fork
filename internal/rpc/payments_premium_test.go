package rpc

import (
        "context"
        "errors"
        "strconv"
        "testing"
        "time"

        "github.com/iamxvbaba/td/tg"
        "github.com/iamxvbaba/td/tgerr"
        "go.uber.org/zap/zaptest"

        appaccount "telesrv/internal/app/account"
        appchannels "telesrv/internal/app/channels"
        appusers "telesrv/internal/app/users"
        "telesrv/internal/domain"
        "telesrv/internal/store/memory"
)

type fakePremiumRPCService struct {
        plans          []domain.PremiumPlan
        issued         domain.PremiumPaymentForm
        purchase       domain.PremiumPurchaseRequest
        purchaseResult domain.PremiumPurchaseResult
        purchaseErr    error
}

func (f *fakePremiumRPCService) BotUserID() int64    { return domain.PremiumBotConfiguredUserID() }
func (f *fakePremiumRPCService) BotUsername() string { return "premiumbot" }
func (f *fakePremiumRPCService) Plans(context.Context) ([]domain.PremiumPlan, error) {
        return append([]domain.PremiumPlan(nil), f.plans...), nil
}
func (f *fakePremiumRPCService) Plan(_ context.Context, months int) (domain.PremiumPlan, error) {
        for _, plan := range f.plans {
                if plan.Months == months {
                        return plan, nil
                }
        }
        return domain.PremiumPlan{}, domain.ErrPremiumPlanUnavailable
}
func (f *fakePremiumRPCService) IssuePaymentForm(_ context.Context, form domain.PremiumPaymentForm) (domain.PremiumPaymentForm, error) {
        f.issued = form
        form.ID = 99112233
        return form, nil
}
func (f *fakePremiumRPCService) Purchase(_ context.Context, req domain.PremiumPurchaseRequest) (domain.PremiumPurchaseResult, error) {
        f.purchase = req
        return f.purchaseResult, f.purchaseErr
}
func (f *fakePremiumRPCService) ActiveEntitlements(context.Context, int64, int) ([]domain.PremiumEntitlement, error) {
        return nil, nil
}
func (f *fakePremiumRPCService) PurchaseHistory(context.Context, int64, int) ([]domain.PremiumEntitlement, error) {
        return nil, nil
}
func (f *fakePremiumRPCService) SweepExpired(context.Context, int, int) ([]domain.User, error) {
        return nil, nil
}
func (f *fakePremiumRPCService) Grant(context.Context, domain.PremiumAdminGrantRequest) (domain.PremiumEntitlement, domain.User, error) {
        return domain.PremiumEntitlement{}, domain.User{}, nil
}
func (f *fakePremiumRPCService) Revoke(context.Context, domain.PremiumAdminRevokeRequest) (domain.User, error) {
        return domain.User{}, nil
}
func (f *fakePremiumRPCService) Refund(context.Context, domain.PremiumRefundRequest) (domain.PremiumPurchaseResult, error) {
        return domain.PremiumPurchaseResult{}, nil
}
func (f *fakePremiumRPCService) CreateGiftCode(context.Context, domain.PremiumGiftCodeCreateRequest) (domain.PremiumGiftCode, error) {
        return domain.PremiumGiftCode{}, domain.ErrPremiumFormInvalid
}
func (f *fakePremiumRPCService) GiftCode(context.Context, string) (domain.PremiumGiftCode, bool, error) {
        return domain.PremiumGiftCode{}, false, nil
}
func (f *fakePremiumRPCService) RedeemGiftCode(context.Context, domain.PremiumGiftCodeRedeemRequest) (domain.PremiumEntitlement, domain.User, error) {
        return domain.PremiumEntitlement{}, domain.User{}, domain.ErrPremiumGiftCodeInvalid
}

func TestBotAPIGiftPremiumSubscriptionUsesCatalogAndStableRequestKey(t *testing.T) {
        ctx := context.Background()
        users := memory.NewUserStore()
        bot, err := users.Create(ctx, domain.User{
                AccessHash: 8201, Phone: "15550008201", FirstName: "Bot Buyer", Bot: true,
        })
        if err != nil {
                t.Fatal(err)
        }
        recipient, err := users.Create(ctx, domain.User{
                AccessHash: 8202, Phone: "15550008202", FirstName: "Recipient",
        })
        if err != nil {
                t.Fatal(err)
        }
        plan := domain.PremiumPlan{
                Months: 3, DurationDays: 90, AmountStars: 750, Enabled: true,
                SortOrder: 10, Label: "3 months", Version: 2,
        }
        premium := &fakePremiumRPCService{
                plans: []domain.PremiumPlan{plan},
                purchaseResult: domain.PremiumPurchaseResult{
                        User:    recipient,
                        Balance: domain.StarsBalance{UserID: bot.ID, Balance: 250},
                },
        }
        router := New(Config{}, Deps{
                Users:   appusers.NewService(users),
                Premium: premium,
        }, zaptest.NewLogger(t), fixedClock{now: time.Unix(1_800_000_000, 0)})

        ok, err := router.BotAPIGiftPremiumSubscription(ctx, bot.ID, recipient.ID, 3, 750,
                domain.PremiumGiftMessage{Text: "Enjoy"}, "update_42")
        if err != nil || !ok {
                t.Fatalf("giftPremiumSubscription = %v,%v", ok, err)
        }
        wantKey := "botapi-premium:" + strconv.FormatInt(bot.ID, 10) + ":update_42"
        if premium.issued.IdempotencyKey != wantKey ||
                premium.issued.BuyerUserID != bot.ID || premium.issued.RecipientUserID != recipient.ID ||
                premium.issued.AmountStars != plan.AmountStars || premium.issued.PlanVersion != plan.Version {
                t.Fatalf("issued form = %+v", premium.issued)
        }
        if premium.purchase.CommandKey != wantKey || premium.purchase.FormID != 99112233 ||
                premium.purchase.RecipientUserID != recipient.ID {
                t.Fatalf("purchase = %+v", premium.purchase)
        }

        if _, err := router.BotAPIGiftPremiumSubscription(ctx, bot.ID, recipient.ID, 3, 751,
                domain.PremiumGiftMessage{}, "update_43"); err == nil || err.Error() != "STAR_COUNT_INVALID" {
                t.Fatalf("wrong catalog price err=%v", err)
        }
}

func premiumRPCTestRouter(t *testing.T) (*Router, *fakePremiumRPCService, *memory.UserStore, domain.User, domain.User) {
        t.Helper()
        ctx := context.Background()
        users := memory.NewUserStore()
        buyer, err := users.Create(ctx, domain.User{AccessHash: 8101, Phone: "15550008101", FirstName: "Buyer"})
        if err != nil {
                t.Fatal(err)
        }
        recipient, err := users.Create(ctx, domain.User{AccessHash: 8102, Phone: "15550008102", FirstName: "Recipient"})
        if err != nil {
                t.Fatal(err)
        }
        premium := &fakePremiumRPCService{plans: []domain.PremiumPlan{{
                Months: 3, DurationDays: 90, AmountStars: 750, Enabled: true,
                SortOrder: 10, Label: "3 months", Version: 2,
        }}}
        now := time.Unix(1_800_000_000, 0)
        router := New(Config{}, Deps{
                Users:   appusers.NewService(users),
                Premium: premium,
        }, zaptest.NewLogger(t), fixedClock{now: now})
        return router, premium, users, buyer, recipient
}

func TestPremiumGiftOptionsAndPaymentFormUseServerCatalog(t *testing.T) {
        r, premium, _, buyer, recipient := premiumRPCTestRouter(t)
        ctx := WithUserID(context.Background(), buyer.ID)

        options, err := r.onPaymentsGetPremiumGiftCodeOptions(ctx, &tg.PaymentsGetPremiumGiftCodeOptionsRequest{})
        if err != nil {
                t.Fatalf("gift options: %v", err)
        }
        if len(options) != 2 || options[0].Users != 1 || options[0].Months != 3 ||
                options[0].Currency != "USD" || options[0].Amount != 750 ||
                options[1].Currency != "XTR" || options[1].Amount != 750 {
                t.Fatalf("gift options = %+v", options)
        }
        invoice := &tg.InputInvoicePremiumGiftStars{
                UserID: &tg.InputUser{UserID: recipient.ID, AccessHash: recipient.AccessHash},
                Months: 3,
        }
        invoice.SetMessage(tg.TextWithEntities{
                Text:     "Enjoy 😀",
                Entities: []tg.MessageEntityClass{&tg.MessageEntityBold{Offset: 6, Length: 2}},
        })
        result, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: invoice})
        if err != nil {
                t.Fatalf("payment form: %v", err)
        }
        form, ok := result.(*tg.PaymentsPaymentFormStars)
        if !ok {
                t.Fatalf("payment form = %T", result)
        }
        if form.FormID != 99112233 || form.BotID != premium.BotUserID() ||
                form.Invoice.Currency != "XTR" || len(form.Invoice.Prices) != 1 ||
                form.Invoice.Prices[0].Amount != 750 || len(form.Users) != 2 {
                t.Fatalf("payment form = %+v", form)
        }
        if premium.issued.BuyerUserID != buyer.ID || premium.issued.RecipientUserID != recipient.ID ||
                premium.issued.PlanVersion != 2 || premium.issued.Message.Text != "Enjoy 😀" {
                t.Fatalf("issued intent = %+v", premium.issued)
        }
}

func TestNativePremiumGiftCodeUsesFiatCheckoutAndRejectsReplay(t *testing.T) {
        r, premium, _, buyer, recipient := premiumRPCTestRouter(t)
        ctx := WithUserID(context.Background(), buyer.ID)
        option := tg.PremiumGiftCodeOption{Users: 1, Months: 3, Currency: "USD", Amount: 750}
        invoice := &tg.InputInvoicePremiumGiftCode{
                Purpose: &tg.InputStorePaymentPremiumGiftCode{
                        Users:    []tg.InputUserClass{&tg.InputUser{UserID: recipient.ID, AccessHash: recipient.AccessHash}},
                        Currency: "USD", Amount: 750,
                },
                Option: option,
        }
        resolved, err := r.resolvePremiumInvoice(ctx, buyer.ID, invoice)
        if err != nil {
                t.Fatalf("resolve fiat Premium gift: %v", err)
        }
        if resolved.EffectiveDebitStars() || resolved.EffectivePaymentCurrency() != "USD" ||
                resolved.EffectivePaymentAmount() != 750 {
                t.Fatalf("resolved fiat invoice = %+v", resolved)
        }
        form, err := r.premiumPaymentForm(ctx, buyer.ID, invoice)
        if err != nil {
                t.Fatalf("fiat Premium payment form: %v", err)
        }
        if _, ok := form.(*tg.PaymentsPaymentForm); !ok {
                t.Fatalf("fiat Premium form = %T, want payments.paymentForm", form)
        }
        if premium.issued.EffectiveDebitStars() || premium.issued.PaymentCurrency != "USD" {
                t.Fatalf("issued fiat form = %+v", premium.issued)
        }

        premium.purchaseResult = domain.PremiumPurchaseResult{Duplicate: true}
        _, err = r.sendPremiumStarsForm(ctx, buyer.ID, 99112233, invoice)
        if !tgerr.Is(err, "INVOICE_ALREADY_PAID") {
                t.Fatalf("paid invoice replay err=%v, want INVOICE_ALREADY_PAID", err)
        }
}

func TestPremiumBotMessageInvoiceUsesStableSingleUseKey(t *testing.T) {
        const (
                buyerID = int64(1000000001)
                botID   = int64(1250000015)
        )
        input := &tg.InputInvoiceMessage{MsgID: 119}
        want := "premiumbot-message:1000000001:1250000015:119"
        if got := premiumPaymentFormIdempotencyKey(buyerID, botID, input); got != want {
                t.Fatalf("message invoice key=%q, want %q", got, want)
        }
        if got := premiumPaymentFormIdempotencyKey(buyerID, botID, input); got != want {
                t.Fatalf("repeated message invoice key=%q, want %q", got, want)
        }
        if got := premiumPaymentFormIdempotencyKey(buyerID, botID, &tg.InputInvoiceMessage{MsgID: 120}); got == want {
                t.Fatalf("different message reused key %q", got)
        }
        if got := premiumPaymentFormIdempotencyKey(buyerID, botID, &tg.InputInvoicePremiumGiftStars{}); got != "" {
                t.Fatalf("native invoice key=%q, want empty", got)
        }
        if err := premiumPaymentErr(domain.ErrPremiumInvoiceAlreadyPaid); !tgerr.Is(err, "INVOICE_ALREADY_PAID") {
                t.Fatalf("already-paid mapping=%v, want INVOICE_ALREADY_PAID", err)
        }
}

func TestNativePremiumSubscriptionMapsMonthlyAndUpgradePlans(t *testing.T) {
        r, premium, _, buyer, _ := premiumRPCTestRouter(t)
        premium.plans = []domain.PremiumPlan{
                {Months: 12, DurationDays: 365, AmountStars: 2400, Enabled: true, SortOrder: 5, Label: "1 year", Version: 3},
                {Months: 1, DurationDays: 30, AmountStars: 300, Enabled: true, SortOrder: 50, Label: "1 month", Version: 7},
                {Months: 6, DurationDays: 180, AmountStars: 1500, Enabled: false, SortOrder: 1, Label: "disabled", Version: 9},
        }
        ctx := WithUserID(context.Background(), buyer.ID)
        invoice := func(upgrade bool) tg.InputInvoiceClass {
                return &tg.InputInvoiceStars{Purpose: &tg.InputStorePaymentPremiumSubscription{Upgrade: upgrade}}
        }
        monthly, err := r.resolvePremiumInvoice(ctx, buyer.ID, invoice(false))
        if err != nil || monthly.Months != 1 || monthly.AmountStars != 300 || monthly.PlanVersion != 7 {
                t.Fatalf("native monthly invoice = %+v err=%v", monthly, err)
        }
        yearly, err := r.resolvePremiumInvoice(ctx, buyer.ID, invoice(true))
        if err != nil || yearly.Months != 12 || yearly.AmountStars != 2400 || yearly.PlanVersion != 3 {
                t.Fatalf("native upgrade invoice = %+v err=%v", yearly, err)
        }
        if _, err := r.resolvePremiumInvoice(ctx, buyer.ID, &tg.InputInvoiceStars{
                Purpose: &tg.InputStorePaymentPremiumSubscription{Restore: true},
        }); !tgerr.Is(err, "INVOICE_INVALID") {
                t.Fatalf("unverifiable native restore err=%v, want INVOICE_INVALID", err)
        }
}

func TestPremiumGiftInvoiceRejectsSelfBotAndBadEntityBounds(t *testing.T) {
        r, _, users, buyer, recipient := premiumRPCTestRouter(t)
        ctx := WithUserID(context.Background(), buyer.ID)
        deleted, err := users.Create(context.Background(), domain.User{
                AccessHash: 8103, Phone: "15550008103", FirstName: "Deleted", Deleted: true,
        })
        if err != nil {
                t.Fatal(err)
        }
        system := domain.PremiumBotUser()
        bot, err := users.Create(context.Background(), domain.User{
                AccessHash: 8104, Phone: "15550008104", FirstName: "RegularBot", Bot: true,
        })
        if err != nil {
                t.Fatal(err)
        }

        for name, invoice := range map[string]*tg.InputInvoicePremiumGiftStars{
                "self": {
                        UserID: &tg.InputUser{UserID: buyer.ID, AccessHash: buyer.AccessHash},
                        Months: 3,
                },
                "bad access hash": {
                        UserID: &tg.InputUser{UserID: recipient.ID, AccessHash: recipient.AccessHash + 1},
                        Months: 3,
                },
                "deleted": {
                        UserID: &tg.InputUser{UserID: deleted.ID, AccessHash: deleted.AccessHash},
                        Months: 3,
                },
        } {
                t.Run(name, func(t *testing.T) {
                        if _, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: invoice}); err == nil {
                                t.Fatal("invalid Premium gift invoice was accepted")
                        }
                })
        }

        // Раунд 59: подписка за звёзды боту/служебному аккаунту проходит выпуск
        // формы (paymentFormStars) — эталонный лог тестового сервера. Отказ
        // переезжает на sendStarsForm: 406 PRECHECKOUT_FAILED (см.
        // TestPremiumStarsGiftToBotFormOpensThenPrecheckoutFailed).
        for _, invoice := range []*tg.InputInvoicePremiumGiftStars{
                {
                        UserID: &tg.InputUser{UserID: system.ID, AccessHash: system.AccessHash},
                        Months: 3,
                },
                {
                        UserID: &tg.InputUser{UserID: bot.ID, AccessHash: bot.AccessHash},
                        Months: 3,
                },
        } {
                form, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: invoice})
                if err != nil {
                        t.Fatalf("bot gift payment form: %v", err)
                }
                if _, ok := form.(*tg.PaymentsPaymentFormStars); !ok {
                        t.Fatalf("bot gift payment form = %T, want PaymentsPaymentFormStars", form)
                }
        }

        badEntity := &tg.InputInvoicePremiumGiftStars{
                UserID: &tg.InputUser{UserID: recipient.ID, AccessHash: recipient.AccessHash},
                Months: 3,
        }
        badEntity.SetMessage(tg.TextWithEntities{
                Text:     "😀",
                Entities: []tg.MessageEntityClass{&tg.MessageEntityBold{Offset: 1, Length: 2}},
        })
        if _, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: badEntity}); err == nil {
                t.Fatal("out-of-bounds UTF-16 gift entity was accepted")
        }
}

// Раунд 59: эталонный сценарий покупки Premium за звёзды боту (лог тестового
// сервера 07_12_2026_07_14): форма открывается (paymentFormStars), а отказ
// приходит на sendStarsForm кодом 406 PRECHECKOUT_FAILED — по нему клиент
// показывает встроенный алерт «Операция прервана»; параллельно покупателю
// доставляется updateServiceNotification.
func TestPremiumStarsGiftToBotFormOpensThenPrecheckoutFailed(t *testing.T) {
        r, _, users, buyer, _ := premiumRPCTestRouter(t)
        ctx := WithUserID(context.Background(), buyer.ID)
        bot, err := users.Create(context.Background(), domain.User{
                AccessHash: 8105, Phone: "15550008105", FirstName: "Bot", Bot: true,
        })
        if err != nil {
                t.Fatal(err)
        }
        invoice := &tg.InputInvoicePremiumGiftStars{
                UserID: &tg.InputUser{UserID: bot.ID, AccessHash: bot.AccessHash},
                Months: 3,
        }
        form, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: invoice})
        if err != nil {
                t.Fatalf("form for bot gift: %v", err)
        }
        starsForm, ok := form.(*tg.PaymentsPaymentFormStars)
        if !ok {
                t.Fatalf("form = %T, want PaymentsPaymentFormStars", form)
        }
        _, err = r.sendPremiumStarsForm(ctx, buyer.ID, starsForm.FormID, invoice)
        if !tgerr.Is(err, "PRECHECKOUT_FAILED") {
                t.Fatalf("send err = %v, want 406 PRECHECKOUT_FAILED", err)
        }
        if code := tgerrCode(err); code != 406 {
                t.Fatalf("error code = %d, want 406", code)
        }
}

func tgerrCode(err error) int {
        var tgErr *tgerr.Error
        if errors.As(err, &tgErr) {
                return tgErr.Code
        }
        return 0
}

// Раунд 59: в контексте розыгрыша (boost_peer задан) варианты подписки для
// розыгрыша содержат только фиатные опции — клиент больше не показывает
// «лишние транзакции в XTR» в выборе подписки для розыгрыша.
func TestPremiumGiftOptionsGiveawayContextExcludesXTR(t *testing.T) {
        r, _, _, buyer, _ := premiumRPCTestRouter(t)
        // Розыгрыш привязывается к каналу: boost_peer обязан быть каналом.
        ctx := WithUserID(context.Background(), buyer.ID)
        channels := memory.NewChannelStore()
        created, err := channels.CreateChannel(context.Background(), domain.CreateChannelRequest{
                CreatorUserID: buyer.ID, Title: "Giveaway Channel", Megagroup: true, Date: 1_800_000_000,
        })
        if err != nil {
                t.Fatal(err)
        }
        r.deps.Channels = appchannels.NewService(channels)
        channel := created.Channel

        boostPeer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
        req := &tg.PaymentsGetPremiumGiftCodeOptionsRequest{}
        req.SetBoostPeer(boostPeer)
        options, err := r.onPaymentsGetPremiumGiftCodeOptions(ctx, req)
        if err != nil {
                t.Fatalf("giveaway options: %v", err)
        }
        if len(options) == 0 {
                t.Fatal("no giveaway options")
        }
        for _, option := range options {
                if option.Currency == "XTR" {
                        t.Fatalf("giveaway context returned XTR option: %+v", option)
                }
        }

        plain, err := r.onPaymentsGetPremiumGiftCodeOptions(ctx, &tg.PaymentsGetPremiumGiftCodeOptionsRequest{})
        if err != nil {
                t.Fatalf("plain options: %v", err)
        }
        hasXTR := false
        for _, option := range plain {
                hasXTR = hasXTR || option.Currency == "XTR"
        }
        if !hasXTR {
                t.Fatal("plain gift options lost XTR variant")
        }
}

func TestPremiumGiftInvoiceRespectsRecipientGiftPrivacy(t *testing.T) {
        r, _, _, buyer, recipient := premiumRPCTestRouter(t)
        settingsStore := memory.NewPasswordStore()
        account := appaccount.NewService(settingsStore, appaccount.WithAccountSettings(settingsStore))
        r.deps.Account = account
        if _, err := account.SetGlobalPrivacy(context.Background(), recipient.ID, domain.GlobalPrivacy{
                DisallowedGifts: domain.DisallowedGifts{PremiumGifts: true},
        }); err != nil {
                t.Fatalf("set recipient gift privacy: %v", err)
        }
        ctx := WithUserID(context.Background(), buyer.ID)
        full, err := r.buildUserFullProjection(ctx, buyer.ID, recipient)
        if err != nil {
                t.Fatalf("build privacy-aware userFull: %v", err)
        }
        gifts, ok := full.GetDisallowedGifts()
        if !ok || !gifts.DisallowPremiumGifts {
                t.Fatalf("userFull disallowed_gifts=%+v ok=%v", gifts, ok)
        }
        _, err = r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{
                Invoice: &tg.InputInvoicePremiumGiftStars{
                        UserID: &tg.InputUser{UserID: recipient.ID, AccessHash: recipient.AccessHash},
                        Months: 3,
                },
        })
        if !tgerr.Is(err, "USER_PRIVACY_RESTRICTED") {
                t.Fatalf("privacy-restricted Premium gift err=%v", err)
        }
}

func TestPremiumLayer228ConstructorIDsAndGiftActionFlags(t *testing.T) {
        ids := map[string]struct {
                got, want uint32
        }{
                "inputInvoicePremiumGiftStars":         {tg.InputInvoicePremiumGiftStarsTypeID, 0xdabab2ef},
                "payments.paymentFormStars":            {tg.PaymentsPaymentFormStarsTypeID, 0x7bf6b15c},
                "premiumGiftCodeOption":                {tg.PremiumGiftCodeOptionTypeID, 0x257e962b},
                "messageActionGiftPremium":             {tg.MessageActionGiftPremiumTypeID, 0x48e91302},
                "starsTransactionPeerPremiumBot":       {tg.StarsTransactionPeerPremiumBotTypeID, 0x250dbaf8},
                "inputStorePaymentPremiumSubscription": {tg.InputStorePaymentPremiumSubscriptionTypeID, 0xa6751e66},
        }
        for name, id := range ids {
                if id.got != id.want {
                        t.Errorf("%s id = %#x, want %#x", name, id.got, id.want)
                }
        }
        invoice := &tg.InputInvoicePremiumGiftStars{
                UserID: &tg.InputUser{UserID: 77, AccessHash: 88},
                Months: 3,
        }
        invoice.SetMessage(tg.TextWithEntities{
                Text: "gift",
                Entities: []tg.MessageEntityClass{
                        &tg.MessageEntityBold{Offset: 0, Length: 4},
                },
        })
        wireInvoice := &tg.InputInvoicePremiumGiftStars{}
        tlRoundTrip(t, invoice, wireInvoice)
        if !wireInvoice.Flags.Has(0) || wireInvoice.Months != 3 {
                t.Fatalf("Premium invoice flags=%032b months=%d, want message bit 0 and 3 months",
                        uint32(wireInvoice.Flags), wireInvoice.Months)
        }
        option := &tg.PremiumGiftCodeOption{Users: 1, Months: 3, Currency: "XTR", Amount: 750}
        wireOption := &tg.PremiumGiftCodeOption{}
        tlRoundTrip(t, option, wireOption)
        if !wireOption.Flags.Zero() || wireOption.Currency != "XTR" || wireOption.Amount != 750 {
                t.Fatalf("XTR Premium option round-trip=%+v, want no store flags", wireOption)
        }
        action := &tg.MessageActionGiftPremium{Currency: "XTR", Amount: 750, Days: 90}
        action.SetMessage(tg.TextWithEntities{Text: "gift", Entities: []tg.MessageEntityClass{}})
        wire := &tg.MessageActionGiftPremium{}
        tlRoundTrip(t, action, wire)
        if !wire.Flags.Has(1) || wire.Flags.Has(0) {
                t.Fatalf("gift action flags = %032b, want message bit 1 only", uint32(wire.Flags))
        }
        message, ok := wire.GetMessage()
        if !ok || message.Text != "gift" || wire.Currency != "XTR" || wire.Amount != 750 || wire.Days != 90 {
                t.Fatalf("gift action round-trip = %+v message=%+v ok=%v", wire, message, ok)
        }
}
