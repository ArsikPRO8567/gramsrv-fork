package rpc

import (
        "context"
        "errors"
        "strings"
        "time"
        "unicode/utf8"

        "github.com/iamxvbaba/td/tg"
        "github.com/iamxvbaba/td/tgerr"
        "github.com/iamxvbaba/td/tlprofile"
        "go.uber.org/zap"

        "telesrv/internal/domain"
)

// Предоплаченные розыгрыши канала (раунд 60, prepaidGiveaway /
// prepaidStarsGiveaway): payments.launchPrepaidGiveaway запускает запись,
// созданную в админке; список доступных выдаётся в premium.boostsStatus.

func prepaidGiveawayInvalidErr() error { return tgerr.New(400, "PREPAID_GIVEAWAY_INVALID") }

func prepaidGiveawayUnavailableErr() error { return tgerr.New(400, "PREPAID_GIVEAWAY_NOT_FOUND") }

func (r *Router) registerPaymentsPrepaid(d *tlprofile.Dispatcher) {
        registerRPC[*tg.PaymentsLaunchPrepaidGiveawayRequest](d, tlprofile.SemanticMethodPaymentsLaunchPrepaidGiveaway, func(ctx context.Context, req *tg.PaymentsLaunchPrepaidGiveawayRequest) (any, error) {
                return r.onPaymentsLaunchPrepaidGiveaway(ctx, req)
        })
}

// prepaidGiveawaysForChannel — optional read capability on Channels.
type prepaidGiveawayChannelStore interface {
        ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error)
}

// launchPrepaidGiveawayStore — optional write capability on Stars purchases.
type launchPrepaidGiveawayStore interface {
        LaunchPrepaidStarsGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error)
}

// tgPrepaidGiveaways проецирует записи канала в официальные конструкторы
// prepaidGiveaway#b2539d54 / prepaidStarsGiveaway#9a9d77e0.
func tgPrepaidGiveaways(items []domain.ChannelPrepaidGiveaway) []tg.PrepaidGiveawayClass {
        if len(items) == 0 {
                return nil
        }
        out := make([]tg.PrepaidGiveawayClass, 0, len(items))
        for _, item := range items {
                switch item.Kind {
                case domain.PrepaidGiveawayPremium:
                        out = append(out, &tg.PrepaidGiveaway{
                                ID: item.GiveawayID, Months: item.Months, Quantity: item.Quantity, Date: item.CreatedAt,
                        })
                case domain.PrepaidGiveawayStars:
                        out = append(out, &tg.PrepaidStarsGiveaway{
                                ID: item.GiveawayID, Stars: item.Stars, Quantity: item.Quantity, Boosts: item.Boosts, Date: item.CreatedAt,
                        })
                }
        }
        return out
}

// onPremiumBoostsStatusPrepaid дополняет boostsStatus списком доступных
// предоплаченных розыгрышей канала (flags.3 prepaid_giveaways).
func (r *Router) onPremiumBoostsStatusPrepaid(ctx context.Context, viewerUserID, channelID int64, out *tg.PremiumBoostsStatus) {
        store, ok := r.deps.Channels.(prepaidGiveawayChannelStore)
        if !ok || out == nil {
                return
        }
        items, err := store.ListPrepaidGiveaways(ctx, channelID, domain.PrepaidGiveawayAvailable, 100)
        if err != nil {
                r.log.Warn("list prepaid giveaways failed", zap.Int64("channel_id", channelID), zap.Error(err))
                return
        }
        if prepaid := tgPrepaidGiveaways(items); len(prepaid) > 0 {
                out.SetPrepaidGiveaways(prepaid)
        }
        _ = viewerUserID
}

// validatePrepaidStarsPurpose строит StarsGiveawayPurchase из purpose
// payments.launchPrepaidGiveaway без привязки к фиат-опциям: параметры
// пакета (звёзды/победители/бусты) берутся из предоплаченной записи.
func (r *Router) validatePrepaidStarsPurpose(ctx context.Context, userID int64, purpose *tg.InputStorePaymentStarsGiveaway) (domain.StarsGiveawayPurchase, error) {
        if purpose == nil || purpose.RandomID == 0 || purpose.UntilDate <= 0 || purpose.BoostPeer == nil {
                return domain.StarsGiveawayPurchase{}, prepaidGiveawayInvalidErr()
        }
        now := int(r.clock.Now().Unix())
        if purpose.UntilDate <= now || purpose.UntilDate > now+7*24*60*60 || len(purpose.AdditionalPeers) > 10 ||
                len(purpose.CountriesISO2) > 10 || len([]rune(purpose.PrizeDescription)) > 128 {
                return domain.StarsGiveawayPurchase{}, prepaidGiveawayInvalidErr()
        }
        boostPeer, err := r.starsGiveawayAdminChannel(ctx, userID, purpose.BoostPeer)
        if err != nil {
                return domain.StarsGiveawayPurchase{}, err
        }
        additional := make([]domain.Peer, 0, len(purpose.AdditionalPeers))
        seenChannels := map[int64]struct{}{boostPeer.ID: struct{}{}}
        for _, input := range purpose.AdditionalPeers {
                peer, err := r.starsGiveawayAdminChannel(ctx, userID, input)
                if err != nil {
                        return domain.StarsGiveawayPurchase{}, err
                }
                if _, exists := seenChannels[peer.ID]; exists {
                        return domain.StarsGiveawayPurchase{}, prepaidGiveawayInvalidErr()
                }
                seenChannels[peer.ID] = struct{}{}
                additional = append(additional, peer)
        }
        countries := append([]string(nil), purpose.CountriesISO2...)
        seenCountries := make(map[string]struct{}, len(countries))
        for _, country := range countries {
                if len(country) != 2 || country != strings.ToUpper(country) || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
                        return domain.StarsGiveawayPurchase{}, prepaidGiveawayInvalidErr()
                }
                if _, exists := seenCountries[country]; exists {
                        return domain.StarsGiveawayPurchase{}, prepaidGiveawayInvalidErr()
                }
                seenCountries[country] = struct{}{}
        }
        return domain.StarsGiveawayPurchase{
                BoostPeer: boostPeer, AdditionalPeers: additional, CountriesISO2: countries,
                PrizeDescription: purpose.PrizeDescription, RandomID: purpose.RandomID, UntilDate: purpose.UntilDate,
                OnlyNewSubscribers: purpose.OnlyNewSubscribers, WinnersAreVisible: purpose.WinnersAreVisible,
        }, nil
}

// onPaymentsLaunchPrepaidGiveaway — запуск предоплаченного розыгрыша
// администратором канала. Звёздные записи публикуют сообщение розыгрыша и
// создают кампанию stars_giveaways без списаний; подписочные (premium)
// публикуют messageMediaGiveaway с months.
func (r *Router) onPaymentsLaunchPrepaidGiveaway(ctx context.Context, req *tg.PaymentsLaunchPrepaidGiveawayRequest) (tg.UpdatesClass, error) {
        if req == nil || req.GiveawayID <= 0 {
                return nil, inputRequestInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        store, ok := r.deps.Channels.(interface {
                ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error)
                GetPrepaidGiveawayByID(ctx context.Context, giveawayID int64) (domain.ChannelPrepaidGiveaway, error)
        })
        if !ok {
                return nil, notImplementedErr()
        }
        prepaid, err := store.GetPrepaidGiveawayByID(ctx, req.GiveawayID)
        if err != nil {
                return nil, prepaidGiveawayUnavailableErr()
        }
        // Право запуска: администратор канала записи (в т.ч. создатель).
        if _, err := r.starsGiveawayAdminChannel(ctx, userID, &tg.InputPeerChannel{ChannelID: prepaid.ChannelID, AccessHash: 0}); err != nil {
                return nil, err
        }
        if prepaid.Status != domain.PrepaidGiveawayAvailable {
                return nil, prepaidGiveawayUnavailableErr()
        }
        now := int(r.clock.Now().Unix())
        switch purpose := req.Purpose.(type) {
        case *tg.InputStorePaymentStarsGiveaway:
                giveaway, err := r.validatePrepaidStarsPurpose(ctx, userID, purpose)
                if err != nil {
                        return nil, err
                }
                if prepaid.ChannelID != giveaway.BoostPeer.ID {
                        return nil, prepaidGiveawayInvalidErr()
                }
                launcher, ok := r.deps.Stars.(launchPrepaidGiveawayStore)
                if !ok {
                        return nil, notImplementedErr()
                }
                result, err := launcher.LaunchPrepaidStarsGiveaway(ctx, userID, prepaid, giveaway, now)
                if err != nil {
                        if errors.Is(err, domain.ErrPrepaidGiveawayUnavailable) {
                                return nil, prepaidGiveawayUnavailableErr()
                        }
                        if errors.Is(err, domain.ErrChannelInvalid) || errors.Is(err, domain.ErrChannelPrivate) ||
                                errors.Is(err, domain.ErrChannelWriteForbidden) || errors.Is(err, domain.ErrChannelAdminRequired) ||
                                errors.Is(err, domain.ErrMessageRandomIDDuplicate) {
                                return nil, channelInvalidErr(err)
                        }
                        return nil, internalErr()
                }
                updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, result.ChannelSend, 0, newViewerPeerCache(r))
                if updates == nil {
                        updates = &tg.Updates{Date: now}
                }
                if !result.ChannelSend.Duplicate {
                        r.enqueueChannelMessageFanout(ctx, userID, result.ChannelSend, nil)
                        r.pushChannelDiscussionUpdate(ctx, userID, result.ChannelSend.Discussion)
                }
                return updates, nil
        case *tg.InputStorePaymentPremiumGiveaway:
                // Раунд 64: предоплаченный розыгрыш Premium — полный запуск.
                // Валидация purpose (без привязки к планам: месяцы и количество
                // берутся из предоплаченной записи), публикация messageMediaGiveaway
                // с months, создание кампании premium_giveaways (воркер разыграет
                // победителей после until_date — тот же жизненный цикл, что у
                // оплаченного розыгрыша) и атомарное потребление записи.
                // https://corefork.telegram.org/api/giveaways: запуск
                // предоплаченного розыгрыша — payments.launchPrepaidGiveaway с
                // purpose inputStorePaymentPremiumGiveaway.
                peer, err := r.starsGiveawayAdminChannel(ctx, userID, purpose.BoostPeer)
                if err != nil {
                        return nil, err
                }
                if peer.ID != prepaid.ChannelID || purpose.RandomID == 0 || purpose.UntilDate <= now || purpose.UntilDate > now+7*24*60*60 {
                        return nil, prepaidGiveawayInvalidErr()
                }
                if utf8.RuneCountInString(purpose.PrizeDescription) > 128 {
                        return nil, prepaidGiveawayInvalidErr()
                }
                additional := make([]domain.Peer, 0, len(purpose.AdditionalPeers))
                seen := map[int64]struct{}{peer.ID: struct{}{}}
                for _, input := range purpose.AdditionalPeers {
                        addPeer, err := r.starsGiveawayAdminChannel(ctx, userID, input)
                        if err != nil {
                                return nil, err
                        }
                        if _, exists := seen[addPeer.ID]; exists {
                                return nil, prepaidGiveawayInvalidErr()
                        }
                        seen[addPeer.ID] = struct{}{}
                        additional = append(additional, addPeer)
                }
                countries := make([]string, 0, len(purpose.CountriesISO2))
                for _, country := range purpose.CountriesISO2 {
                        code := strings.ToUpper(strings.TrimSpace(country))
                        if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
                                return nil, prepaidGiveawayInvalidErr()
                        }
                        countries = append(countries, code)
                }
                launcher, ok := r.deps.Stars.(interface {
                        LaunchPrepaidPremiumGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error)
                })
                if !ok {
                        return nil, notImplementedErr()
                }
                result, err := launcher.LaunchPrepaidPremiumGiveaway(ctx, userID, prepaid, domain.StarsGiveawayPurchase{
                        BoostPeer: peer, AdditionalPeers: additional, CountriesISO2: countries,
                        PrizeDescription: purpose.PrizeDescription, RandomID: purpose.RandomID,
                        UntilDate: purpose.UntilDate, OnlyNewSubscribers: purpose.OnlyNewSubscribers,
                        WinnersAreVisible: purpose.WinnersAreVisible,
                        Users: prepaid.Quantity, Months: prepaid.Months,
                }, now)
                if err != nil {
                        if errors.Is(err, domain.ErrPrepaidGiveawayUnavailable) {
                                return nil, prepaidGiveawayUnavailableErr()
                        }
                        if errors.Is(err, domain.ErrChannelInvalid) || errors.Is(err, domain.ErrChannelPrivate) ||
                                errors.Is(err, domain.ErrChannelWriteForbidden) || errors.Is(err, domain.ErrChannelAdminRequired) ||
                                errors.Is(err, domain.ErrMessageRandomIDDuplicate) {
                                return nil, channelInvalidErr(err)
                        }
                        return nil, internalErr()
                }
                updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, result.ChannelSend, 0, newViewerPeerCache(r))
                if updates == nil {
                        updates = &tg.Updates{Date: now}
                }
                if !result.ChannelSend.Duplicate {
                        r.enqueueChannelMessageFanout(ctx, userID, result.ChannelSend, nil)
                        r.pushChannelDiscussionUpdate(ctx, userID, result.ChannelSend.Discussion)
                }
                return updates, nil
        default:
                return nil, prepaidGiveawayInvalidErr()
        }
}

var _ = time.Now
