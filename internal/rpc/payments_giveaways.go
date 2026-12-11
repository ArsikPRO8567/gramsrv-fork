package rpc

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
)

// Официальный запуск Premium-розыгрышей (giveaways): инвойс
// inputInvoicePremiumGiftCode с purpose=inputStorePaymentPremiumGiveaway
// (payGiveAwayByInvoice) и предоплаченный запуск
// payments.launchPrepaidGiveaway (prepaid_giveaways из boostsStatus).
// Последовательность публикаций соответствует официальному дампу:
// messageActionGiveawayLaunch → карточка messageMediaGiveaway(months).

type premiumGiveawayPurpose struct {
	OnlyNewSubscribers bool
	WinnersAreVisible  bool
	BoostPeer          tg.InputPeerClass
	AdditionalPeers    []tg.InputPeerClass
	CountriesISO2      []string
	PrizeDescription   string
	RandomID           int64
	UntilDate          int
	Currency           string
	Amount             int64
	Months             int
	Quantity           int
}

// premiumGiveawayPurposeFromInvoice извлекает форму запуска Premium-розыгрыша
// из инвойса; months/quantity приходят из option (официальный клиент дублирует
// их туда из слайдера розыгрыша).
func premiumGiveawayPurposeFromInvoice(inv tg.InputInvoiceClass) (*tg.InputStorePaymentPremiumGiveaway, *tg.PremiumGiftCodeOption, bool) {
	switch invoice := inv.(type) {
	case *tg.InputInvoicePremiumGiftCode:
		if invoice == nil {
			return nil, nil, false
		}
		purpose, ok := invoice.Purpose.(*tg.InputStorePaymentPremiumGiveaway)
		if !ok || purpose == nil {
			return nil, nil, false
		}
		return purpose, &invoice.Option, true
	default:
		return nil, nil, false
	}
}

func (r *Router) validatePremiumGiveawayLaunch(ctx context.Context, buyerUserID int64, purpose *tg.InputStorePaymentPremiumGiveaway, option *tg.PremiumGiftCodeOption) (domain.ChannelGiveaway, error) {
	if purpose == nil || purpose.RandomID == 0 || purpose.UntilDate <= 0 || purpose.BoostPeer == nil {
		return domain.ChannelGiveaway{}, purposeInvalidErr()
	}
	quantity := 0
	months := 0
	if option != nil {
		// Инвойсный запуск: месяцы/количество и цена приходят из option.
		if option.Months <= 0 || option.Months > domain.MaxPremiumPlanMonths ||
			option.Users <= 0 || option.Users > 100 || option.Currency == "" || option.Amount <= 0 {
			return domain.ChannelGiveaway{}, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
		}
		quantity, months = option.Users, option.Months
	}
	now := int(r.clock.Now().Unix())
	if purpose.UntilDate <= now || purpose.UntilDate > now+7*24*60*60 ||
		len(purpose.AdditionalPeers) > 10 || len(purpose.CountriesISO2) > 10 ||
		len([]rune(purpose.PrizeDescription)) > 128 {
		return domain.ChannelGiveaway{}, purposeInvalidErr()
	}
	boostPeer, err := r.starsGiveawayAdminChannel(ctx, buyerUserID, purpose.BoostPeer)
	if err != nil {
		return domain.ChannelGiveaway{}, err
	}
	additional := make([]domain.Peer, 0, len(purpose.AdditionalPeers))
	seenChannels := map[int64]struct{}{boostPeer.ID: struct{}{}}
	for _, input := range purpose.AdditionalPeers {
		peer, err := r.starsGiveawayAdminChannel(ctx, buyerUserID, input)
		if err != nil {
			return domain.ChannelGiveaway{}, err
		}
		if _, exists := seenChannels[peer.ID]; exists {
			return domain.ChannelGiveaway{}, purposeInvalidErr()
		}
		seenChannels[peer.ID] = struct{}{}
		additional = append(additional, peer)
	}
	countries := append([]string(nil), purpose.CountriesISO2...)
	seenCountries := make(map[string]struct{}, len(countries))
	for _, country := range countries {
		if len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
			return domain.ChannelGiveaway{}, purposeInvalidErr()
		}
		if _, exists := seenCountries[country]; exists {
			return domain.ChannelGiveaway{}, purposeInvalidErr()
		}
		seenCountries[country] = struct{}{}
	}
	giveaway := domain.ChannelGiveaway{
		BuyerUserID:        buyerUserID,
		ChannelID:          boostPeer.ID,
		Kind:               domain.ChannelGiveawayKindPremium,
		Months:             months,
		Quantity:           quantity,
		UntilDate:          purpose.UntilDate,
		CreatedAt:          now,
		OnlyNewSubscribers: purpose.OnlyNewSubscribers,
		WinnersVisible:     purpose.WinnersAreVisible,
		PrizeDescription:   purpose.PrizeDescription,
		AdditionalPeers:    additional,
		CountriesISO2:      countries,
		RandomID:           purpose.RandomID,
	}
	// Предоплаченные запуски приходят без option (месяцы/количество даёт слот)
	// и с пустой ценой; инвойсные обязаны совпадать с option (официальная
	// форма payload) — несовпадение это STARS_FORM_AMOUNT_MISMATCH.
	if option != nil {
		if purpose.Currency == "" || purpose.Amount <= 0 ||
			purpose.Currency != option.Currency || purpose.Amount != option.Amount {
			return domain.ChannelGiveaway{}, starsFormAmountMismatchErr()
		}
		giveaway.PurposeCurrency = purpose.Currency
		giveaway.PurposeAmount = purpose.Amount
	} else {
		if purpose.Currency != "" || purpose.Amount != 0 {
			return domain.ChannelGiveaway{}, starsFormAmountMismatchErr()
		}
	}
	if !giveaway.ValidLaunch(now) {
		return domain.ChannelGiveaway{}, purposeInvalidErr()
	}
	return giveaway, nil
}

// premiumGiveawayLaunchFormIssue выдаёт форму запуска (giveaway_launch_forms).
func (r *Router) premiumGiveawayLaunchForm(ctx context.Context, buyerUserID int64, giveaway domain.ChannelGiveaway, currency string, amount int64) (tg.PaymentsPaymentFormClass, error) {
	service, ok := r.deps.Stars.(giveawayLaunchService)
	if !ok {
		return nil, notImplementedErr()
	}
	now := int(r.clock.Now().Unix())
	form, err := service.IssueGiveawayLaunchForm(ctx, domain.GiveawayLaunchForm{
		BuyerUserID: buyerUserID, Giveaway: giveaway,
		Currency: currency, Amount: amount,
		IssuedAt: now, ExpiresAt: now + 600,
	})
	if err != nil {
		return nil, starsPurchaseErr(err)
	}
	title := "Giveaway launch"
	users := []domain.User{domain.OfficialSystemUser()}
	return &tg.PaymentsPaymentForm{
		FormID: form.FormID,
		BotID:  r.deps.Premium.BotUserID(),
		Title:  title,
		Invoice: tg.Invoice{
			Currency: form.Currency,
			Prices:   []tg.LabeledPrice{{Label: title, Amount: form.Amount}},
		},
		ProviderID: domain.OfficialSystemUserID,
		URL: r.publicLinkQuery("payments/dev-giveaway", url.Values{
			"form_id": []string{strconv.FormatInt(form.FormID, 10)},
		}),
		Users: tgUsersForViewer(buyerUserID, users),
	}, nil
}

// sendPremiumGiveawayLaunch исполняет оплаченную форму запуска: публикует
// официальный запуск и создаёт кампанию. Идемпотентность —
// giveaway_launch_commands по (buyer, form_id) и random_id кампании.
func (r *Router) sendPremiumGiveawayLaunch(ctx context.Context, buyerUserID, formID int64, giveaway domain.ChannelGiveaway, currency string, amount int64) (tg.PaymentsPaymentResultClass, error) {
	if formID == 0 {
		return nil, formIDEmptyErr()
	}
	service, ok := r.deps.Stars.(giveawayLaunchService)
	if !ok {
		return nil, notImplementedErr()
	}
	campaign, cardSend, err := service.SettleGiveawayLaunchForm(ctx, domain.GiveawayLaunchSettle{
		BuyerUserID: buyerUserID, FormID: formID, Giveaway: giveaway,
		Currency: currency, Amount: amount,
		Date:            int(r.clock.Now().Unix()),
		OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx),
	})
	if err != nil {
		if errors.Is(err, domain.ErrChannelInvalid) || errors.Is(err, domain.ErrChannelPrivate) ||
			errors.Is(err, domain.ErrChannelWriteForbidden) || errors.Is(err, domain.ErrChannelAdminRequired) ||
			errors.Is(err, domain.ErrMessageRandomIDDuplicate) {
			return nil, channelInvalidErr(err)
		}
		return nil, starsPurchaseErr(err)
	}
	_ = campaign
	updates := r.channelMessageUpdatesWithPeerCache(ctx, buyerUserID, cardSend, 0, newViewerPeerCache(r))
	if updates == nil {
		updates = &tg.Updates{Date: int(r.clock.Now().Unix())}
	}
	if !cardSend.Duplicate {
		r.enqueueChannelMessageFanout(ctx, buyerUserID, cardSend, nil)
		r.pushChannelDiscussionUpdate(ctx, buyerUserID, cardSend.Discussion)
	}
	return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

// onPaymentsLaunchPrepaidGiveaway запускает предоплаченный розыгрыш
// (prepaid_giveaways): consumes слот, публикует официальный запуск.
func (r *Router) onPaymentsLaunchPrepaidGiveaway(ctx context.Context, req *tg.PaymentsLaunchPrepaidGiveawayRequest) (tg.UpdatesClass, error) {
	if req == nil || req.GiveawayID <= 0 || req.Peer == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, ok := r.deps.Stars.(giveawayLaunchService)
	if !ok {
		return nil, notImplementedErr()
	}
	// Официальные цели: inputStorePaymentPremiumGiveaway (Premium) и
	// inputStorePaymentStarsGiveaway (звёзды). Stars-цель запускается тем же
	// финансовым агрегатом, что и инвойсные звёздные розыгрыши.
	switch purpose := req.Purpose.(type) {
	case *tg.InputStorePaymentPremiumGiveaway:
		giveaway, err := r.validatePremiumGiveawayLaunch(ctx, userID, purpose, nil)
		if err != nil {
			return nil, err
		}
		credit, err := service.ConsumePrepaidGiveawayCredit(ctx, userID, req.GiveawayID, giveaway.RandomID, int(r.clock.Now().Unix()))
		if err != nil {
			return nil, starsPurchaseErr(err)
		}
		// Месяцы и количество победителей даёт предоплаченный слот.
		giveaway.Months = credit.Months
		giveaway.Quantity = credit.Quantity
		if !giveaway.ValidLaunch(giveaway.CreatedAt) {
			return nil, purposeInvalidErr()
		}
		campaign, _, cardSend, err := service.LaunchGiveaway(ctx, giveaway)
		if err != nil {
			return nil, err
		}
		if err := service.MarkPrepaidGiveawayCreditUsed(ctx, credit.ID, campaign.ID); err != nil {
			return nil, internalErr()
		}
		updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, cardSend, 0, newViewerPeerCache(r))
		if updates == nil {
			updates = &tg.Updates{Date: int(r.clock.Now().Unix())}
		}
		if !cardSend.Duplicate {
			r.enqueueChannelMessageFanout(ctx, userID, cardSend, nil)
			r.pushChannelDiscussionUpdate(ctx, userID, cardSend.Discussion)
		}
		return updates, nil
	case *tg.InputStorePaymentStarsGiveaway:
		_, giveawayPurchase, err := r.validateStarsGiveawayPurpose(ctx, userID, purpose)
		if err != nil {
			return nil, err
		}
		credit, err := service.ConsumePrepaidGiveawayCredit(ctx, userID, req.GiveawayID, giveawayPurchase.RandomID, int(r.clock.Now().Unix()))
		if err != nil {
			return nil, starsPurchaseErr(err)
		}
		if credit.Stars != purpose.Stars || credit.Quantity != purpose.Users {
			return nil, starsFormAmountMismatchErr()
		}
		now := int(r.clock.Now().Unix())
		starsGiveaway := domain.ChannelGiveaway{
			BuyerUserID: userID, ChannelID: giveawayPurchase.BoostPeer.ID,
			Kind:  domain.ChannelGiveawayKindStars,
			Stars: purpose.Stars, PerUserStars: giveawayPurchase.PerUserStars,
			Quantity: purpose.Users, UntilDate: purpose.UntilDate, CreatedAt: now,
			OnlyNewSubscribers: purpose.OnlyNewSubscribers, WinnersVisible: purpose.WinnersAreVisible,
			PrizeDescription: purpose.PrizeDescription,
			AdditionalPeers:  giveawayPurchase.AdditionalPeers,
			CountriesISO2:    append([]string(nil), purpose.CountriesISO2...),
			RandomID:         purpose.RandomID,
		}
		campaign, _, cardSend, err := service.LaunchGiveaway(ctx, starsGiveaway)
		if err != nil {
			return nil, err
		}
		if err := service.MarkPrepaidGiveawayCreditUsed(ctx, credit.ID, campaign.ID); err != nil {
			return nil, internalErr()
		}
		updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, cardSend, 0, newViewerPeerCache(r))
		if updates == nil {
			updates = &tg.Updates{Date: int(r.clock.Now().Unix())}
		}
		if !cardSend.Duplicate {
			r.enqueueChannelMessageFanout(ctx, userID, cardSend, nil)
			r.pushChannelDiscussionUpdate(ctx, userID, cardSend.Discussion)
		}
		return updates, nil
	default:
		return nil, purposeInvalidErr()
	}
}

// giveawayLaunchService — сторовый интерфейс запуска розыгрышей, доступный
// через deps.Stars (ленивая типизация, как у прочих фасетов звёздного сервиса).
type giveawayLaunchService interface {
	IssueGiveawayLaunchForm(context.Context, domain.GiveawayLaunchForm) (domain.GiveawayLaunchForm, error)
	SettleGiveawayLaunchForm(context.Context, domain.GiveawayLaunchSettle) (domain.ChannelGiveaway, domain.SendChannelMessageResult, error)
	LaunchGiveaway(context.Context, domain.ChannelGiveaway) (domain.ChannelGiveaway, domain.SendChannelMessageResult, domain.SendChannelMessageResult, error)
	CompleteDueChannelGiveaways(context.Context, int64, int) ([]domain.ChannelGiveawayCompletion, error)
	PrepaidGiveawayCredits(context.Context, int64) ([]domain.PrepaidGiveawayCredit, error)
	ConsumePrepaidGiveawayCredit(context.Context, int64, int64, int64, int) (domain.PrepaidGiveawayCredit, error)
	MarkPrepaidGiveawayCreditUsed(context.Context, int64, int64) error
}
