package admin

// Раунд 56: сервисное сообщение о выдаче Premium — «[пользователь] отправил
// подарок стоимостью n TON (~ n $)» с блоком премиум-подарка
// (messageActionGiftPremium с crypto-парой TON) от имени сервисного аккаунта.

import (
        "context"
        "testing"

        "telesrv/internal/domain"
)

type fakePremiumPlans struct {
        planErr error
}

func (f *fakePremiumPlans) Plan(_ context.Context, months int) (domain.PremiumPlan, error) {
        if f.planErr != nil {
                return domain.PremiumPlan{}, f.planErr
        }
        return domain.PremiumPlan{Months: months, DurationDays: months * 30, AmountStars: int64(months) * 250}, nil
}

func (f *fakePremiumPlans) Catalog(_ context.Context) ([]domain.PremiumPlan, error) {
        return nil, nil
}

func (f *fakePremiumPlans) UpsertPlan(_ context.Context, req domain.PremiumPlanUpsertRequest) (domain.PremiumPlan, error) {
        return domain.PremiumPlan{}, nil
}

func (f *fakePremiumPlans) Entitlements(_ context.Context, _ int64, _ int) ([]domain.PremiumEntitlement, error) {
        return nil, nil
}

func (f *fakePremiumPlans) Payment(_ context.Context, _ int64) (domain.PremiumPaymentDetails, bool, error) {
        return domain.PremiumPaymentDetails{}, false, nil
}

func (f *fakePremiumPlans) Grant(_ context.Context, req domain.PremiumAdminGrantRequest) (domain.PremiumEntitlement, domain.User, error) {
        u := domain.User{ID: req.UserID, PremiumUntil: req.Date + req.DurationDays*86400}
        return domain.PremiumEntitlement{}, u, nil
}

func (f *fakePremiumPlans) Revoke(_ context.Context, req domain.PremiumAdminRevokeRequest) (domain.User, error) {
        return domain.User{ID: req.UserID}, nil
}

func (f *fakePremiumPlans) Refund(_ context.Context, _ domain.PremiumRefundRequest) (domain.PremiumPurchaseResult, error) {
        return domain.PremiumPurchaseResult{}, nil
}

// Раунд 62: выпуск гифткода в настраиваемой выдаче premium (as_giftcode/as_prize).
func (f *fakePremiumPlans) CreateGiftCode(_ context.Context, req domain.PremiumGiftCodeCreateRequest) (domain.PremiumGiftCode, error) {
        slug := "testslug" + req.CommandKey
        return domain.PremiumGiftCode{Slug: slug, Months: req.Months, DurationDays: req.DurationDays}, nil
}

func TestGrantPremiumSendsTonGiftServiceMessage(t *testing.T) {
        ctx := context.Background()
        users := &fakeUsersService{users: map[int64]domain.User{
                1001: {ID: 1001, Phone: "1001", Username: "alice", FirstName: "Alice"},
        }}
        gifts := &fakeGiftMessages{}
        svc := NewService(Dependencies{
                Commands:     newMemoryCommandRepo(),
                Users:        users,
                Premium:      &fakePremiumPlans{},
                GiftMessages: gifts,
                Now:          fixedNow,
        })
        if _, err := svc.GrantPremium(ctx, GrantPremiumRequest{
                CommandMeta: CommandMeta{CommandID: "prem-1", Actor: "ops", Reason: "gift"},
                UserID:      1001,
                Months:      3,
        }); err != nil {
                t.Fatalf("grant premium: %v", err)
        }
        // Цена подписки: план 3 месяца = 750 звёзд → 750 × 5_014_400 нанотонов.
        wantNanoton := domain.PremiumGiftTonNanoton(750)
        if len(gifts.premiumMessages) != 1 {
                t.Fatalf("premium service messages = %d, want 1", len(gifts.premiumMessages))
        }
        msg := gifts.premiumMessages[0]
        if msg.Days != 90 {
                t.Fatalf("days = %d, want plan duration 90", msg.Days)
        }
        if msg.CryptoCurrency != "TON" || msg.CryptoAmount != wantNanoton {
                t.Fatalf("crypto = %s/%d, want TON/%d", msg.CryptoCurrency, msg.CryptoAmount, wantNanoton)
        }
        if msg.Currency != "USD" || msg.Amount != domain.GiftTonUsdCents(wantNanoton) {
                t.Fatalf("fiat = %s/%d, want USD/%d (~$ equivalent of TON price)", msg.Currency, msg.Amount, domain.GiftTonUsdCents(wantNanoton))
        }
        // Отправитель — сервисный аккаунт 777000, ключ идемпотентности — команда.
        if gifts.lastSender != domain.OfficialSystemUserID {
                t.Fatalf("sender = %d, want 777000", gifts.lastSender)
        }
        if len(gifts.lastKeys) != 1 || gifts.lastKeys[0] != "prem-1" {
                t.Fatalf("grant keys = %v, want command id", gifts.lastKeys)
        }
}

func TestGrantPremiumPlanUnavailableUsesFallbackPrice(t *testing.T) {
        ctx := context.Background()
        users := &fakeUsersService{users: map[int64]domain.User{
                1001: {ID: 1001, Phone: "1001"},
        }}
        gifts := &fakeGiftMessages{}
        svc := NewService(Dependencies{
                Commands:     newMemoryCommandRepo(),
                Users:        users,
                Premium:      &fakePremiumPlans{planErr: domain.ErrPremiumPlanUnavailable},
                GiftMessages: gifts,
                Now:          fixedNow,
        })
        if _, err := svc.GrantPremium(ctx, GrantPremiumRequest{
                CommandMeta: CommandMeta{CommandID: "prem-2", Actor: "ops", Reason: "gift"},
                UserID:      1001,
                Months:      1,
        }); err != nil {
                t.Fatalf("grant premium without plan: %v", err)
        }
        if len(gifts.premiumMessages) != 1 {
                t.Fatalf("premium service messages = %d, want 1", len(gifts.premiumMessages))
        }
        msg := gifts.premiumMessages[0]
        // Fallback: 250 звёзд/месяц → 30 дней.
        wantNanoton := domain.PremiumGiftTonNanoton(250)
        if msg.Days != 30 || msg.CryptoAmount != wantNanoton {
                t.Fatalf("days/crypto = %d/%d, want 30/%d", msg.Days, msg.CryptoAmount, wantNanoton)
        }
        if msg.Amount != domain.GiftTonUsdCents(wantNanoton) {
                t.Fatalf("fiat = %d, want %d", msg.Amount, domain.GiftTonUsdCents(wantNanoton))
        }
}

func TestGrantPremiumRevokeSendsNoGiftMessage(t *testing.T) {
        ctx := context.Background()
        users := &fakeUsersService{users: map[int64]domain.User{
                1001: {ID: 1001, Phone: "1001", PremiumUntil: int(fixedNow().AddDate(0, 1, 0).Unix())},
        }}
        gifts := &fakeGiftMessages{}
        svc := NewService(Dependencies{
                Commands:     newMemoryCommandRepo(),
                Users:        users,
                Premium:      &fakePremiumPlans{},
                GiftMessages: gifts,
                Now:          fixedNow,
        })
        if _, err := svc.GrantPremium(ctx, GrantPremiumRequest{
                CommandMeta: CommandMeta{CommandID: "prem-3", Actor: "ops", Reason: "revoke"},
                UserID:      1001,
                Months:      0,
        }); err != nil {
                t.Fatalf("revoke premium: %v", err)
        }
        if len(gifts.premiumMessages) != 0 || len(gifts.starsMessages) != 0 {
                t.Fatalf("revoke sent gift messages: %+v/%+v", gifts.premiumMessages, gifts.starsMessages)
        }
}

func TestSetBotPopularityCommand(t *testing.T) {
        ctx := context.Background()
        bots := &fakeBotService{}
        svc := NewService(Dependencies{
                Commands: newMemoryCommandRepo(),
                Users:    &fakeUsersService{users: map[int64]domain.User{}},
                Bots:     bots,
                Now:      fixedNow,
        })
        // Dry-run не меняет стор.
        if _, err := svc.SetBotPopularity(ctx, SetBotPopularityRequest{
                CommandMeta:  CommandMeta{CommandID: "pop-1", Actor: "ops", Reason: "promote", DryRun: true},
                BotUserID:    2001,
                MonthlyUsers: 15000,
                Popular:      true,
        }); err != nil {
                t.Fatalf("dry-run: %v", err)
        }
        if bots.popularityCalls != 0 {
                t.Fatalf("dry-run touched the store %d times", bots.popularityCalls)
        }
        if _, err := svc.SetBotPopularity(ctx, SetBotPopularityRequest{
                CommandMeta:  CommandMeta{CommandID: "pop-2", Actor: "ops", Reason: "promote"},
                BotUserID:    2001,
                MonthlyUsers: 15000,
                Popular:      true,
        }); err != nil {
                t.Fatalf("confirm: %v", err)
        }
        if bots.popularityCalls != 1 || bots.lastBotUserID != 2001 || bots.lastMonthlyUsers != 15000 || !bots.lastPopular {
                t.Fatalf("store call = %+v", bots)
        }
        // Отрицательная аудитория и системные боты отклоняются.
        if _, err := svc.SetBotPopularity(ctx, SetBotPopularityRequest{
                CommandMeta:  CommandMeta{CommandID: "pop-3", Actor: "ops", Reason: "bad"},
                BotUserID:    2001,
                MonthlyUsers: -1,
        }); err == nil {
                t.Fatalf("negative monthly_users accepted")
        }
        if _, err := svc.SetBotPopularity(ctx, SetBotPopularityRequest{
                CommandMeta: CommandMeta{CommandID: "pop-4", Actor: "ops", Reason: "system"},
                BotUserID:   domain.BotFatherUserID,
                Popular:     true,
        }); err == nil {
                t.Fatalf("system bot accepted")
        }
}
