package rpc

// Раунд 56: розыгрыш Premium-подписок и гифткоды.
//
// Варианты розыгрыша (payments.getPremiumGiftCodeOptions с boost_peer)
// строятся из каталога Premium-планов админки: один вариант на каждый
// включённый план (fiat + XTR), Users=1 — клиент умножает цену на число
// победителей. Ранее метод отвечал BOOST_PEER_INVALID, из-за чего в настройках
// розыгрыша не было ни одного варианта.
//
// Оплата розыгрыша обслуживается Premium Bot: фиатная форма — без URL
// (нативный ввод карты), звёздная — paymentFormStars. Запуск публикует
// карточку розыгрыша в канале (messageMediaGiveaway с months) и создаёт
// запись premium_giveaways; победителей разыгрывает воркер.
//
// Гифткоды: payments.checkGiftCode (просмотр статуса) и payments.applyGiftCode
// (активация). Активировать могут только пользователи и служебные боты.

import (
        "context"
        "errors"
        "fmt"
        "strings"
        "unicode/utf8"

        "github.com/iamxvbaba/td/tg"
        "github.com/iamxvbaba/td/tgerr"

        "telesrv/internal/branding"
        "telesrv/internal/domain"
)

// premiumGiveawayPurpose извлекает purpose розыгрыша из invoice.
func premiumGiveawayPurpose(invoice tg.InputInvoiceClass) (*tg.InputStorePaymentPremiumGiveaway, bool) {
        typed, ok := invoice.(*tg.InputInvoicePremiumGiftCode)
        if !ok || typed == nil {
                return nil, false
        }
        purpose, ok := typed.Purpose.(*tg.InputStorePaymentPremiumGiveaway)
        if !ok || purpose == nil {
                return nil, false
        }
        return purpose, true
}

// isPremiumGiveawayInvoice — invoice оплаты розыгрыша Premium.
func isPremiumGiveawayInvoice(invoice tg.InputInvoiceClass) bool {
        _, ok := premiumGiveawayPurpose(invoice)
        return ok
}

// premiumGiveawayOptionTotalStars — XTR-вариант option (оплата звёздами).
func premiumGiveawayOptionIsStars(option tg.PremiumGiftCodeOption) bool {
        return option.Currency == domain.PremiumCurrencyStars
}

// resolvePremiumGiveawayInvoice валидирует invoice розыгрыша и возвращает
// платёжное намерение (StarsPurchaseForm с Kind=premium_giveaway).
func (r *Router) resolvePremiumGiveawayInvoice(
        ctx context.Context,
        userID int64,
        invoice *tg.InputInvoicePremiumGiftCode,
) (domain.StarsPurchaseForm, error) {
        if invoice == nil || r.deps.Premium == nil || r.deps.Stars == nil {
                return domain.StarsPurchaseForm{}, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
        }
        purpose := invoice.Purpose.(*tg.InputStorePaymentPremiumGiveaway)
        option := invoice.Option
        if option.Users <= 0 || option.Users > 10000 || option.Months <= 0 || option.Amount <= 0 || option.Currency == "" {
                return domain.StarsPurchaseForm{}, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
        }
        if utf8.RuneCountInString(purpose.PrizeDescription) > 128 {
                return domain.StarsPurchaseForm{}, tgerr.New(400, "PRIZE_DESCRIPTION_INVALID")
        }
        plan, err := r.deps.Premium.Plan(ctx, option.Months)
        if err != nil {
                return domain.StarsPurchaseForm{}, premiumPaymentErr(err)
        }
        // Канал-буст-пир: вызывающий — активный админ с правом постинга.
        boostPeer, err := r.starsGiveawayAdminChannel(ctx, userID, purpose.BoostPeer)
        if err != nil {
                return domain.StarsPurchaseForm{}, err
        }
        additional := make([]domain.Peer, 0, len(purpose.AdditionalPeers))
        for _, peer := range purpose.AdditionalPeers {
                resolved, err := r.starsGiveawayAdminChannel(ctx, userID, peer)
                if err != nil {
                        return domain.StarsPurchaseForm{}, err
                }
                if resolved.ID == boostPeer.ID {
                        return domain.StarsPurchaseForm{}, tgerr.New(400, "ARGUMENT_INVALID")
                }
                additional = append(additional, resolved)
        }
        countries := make([]string, 0, len(purpose.CountriesISO2))
        for _, country := range purpose.CountriesISO2 {
                code := strings.ToUpper(strings.TrimSpace(country))
                if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
                        return domain.StarsPurchaseForm{}, tgerr.New(400, "GIVEAWAY_INVALID")
                }
                countries = append(countries, code)
        }
        now := int(r.clock.Now().Unix())
        if purpose.UntilDate <= now || purpose.UntilDate > now+7*24*60*60 || purpose.RandomID == 0 {
                return domain.StarsPurchaseForm{}, tgerr.New(400, "GIVEAWAY_INVALID")
        }
        // Цена: для fiat — план × участники в валюте плана; для XTR —
        // amount_stars плана × участники.
        starsTotal := option.Amount
        if !premiumGiveawayOptionIsStars(option) {
                if purpose.Currency != plan.EffectiveFiatCurrency() || option.Currency != purpose.Currency ||
                        option.Amount != plan.EffectiveFiatAmount()*int64(option.Users) {
                        return domain.StarsPurchaseForm{}, starsFormAmountMismatchErr()
                }
        } else {
                if plan.AmountStars <= 0 || option.Amount != plan.AmountStars*int64(option.Users) {
                        return domain.StarsPurchaseForm{}, starsFormAmountMismatchErr()
                }
                starsTotal = option.Amount
        }
        return domain.StarsPurchaseForm{
                Kind:    domain.StarsPurchasePremiumGiveaway,
                BuyerUserID: userID,
                Giveaway: &domain.StarsGiveawayPurchase{
                        BoostPeer: boostPeer, AdditionalPeers: additional, CountriesISO2: countries,
                        PrizeDescription: purpose.PrizeDescription, RandomID: purpose.RandomID,
                        UntilDate: purpose.UntilDate, Users: option.Users, Months: plan.Months,
                },
                Stars: starsTotal, Currency: option.Currency, Amount: option.Amount,
                IssuedAt: 0, ExpiresAt: 0,
        }, nil
}

// premiumGiveawayPaymentForm выпускает форму оплаты розыгрыша.
// Fiat — нативная форма без URL (ввод карты в клиенте), XTR — paymentFormStars.
func (r *Router) premiumGiveawayPaymentForm(ctx context.Context, userID int64, invoice *tg.InputInvoicePremiumGiftCode) (tg.PaymentsPaymentFormClass, error) {
        form, err := r.resolvePremiumGiveawayInvoice(ctx, userID, invoice)
        if err != nil {
                return nil, err
        }
        service, ok := r.deps.Stars.(starsPurchaseService)
        if !ok {
                return nil, notImplementedErr()
        }
        now := int(r.clock.Now().Unix())
        persisted, err := service.IssuePurchaseForm(ctx, domain.StarsPurchaseForm{
                Kind: form.Kind, BuyerUserID: form.BuyerUserID, Giveaway: form.Giveaway,
                Stars: form.Stars, Currency: form.Currency, Amount: form.Amount,
                IssuedAt: now, ExpiresAt: now + 600,
        })
        if err != nil {
                return nil, starsPurchaseErr(err)
        }
        botID := r.paymentsServicerBotID()
        users := []domain.User{domain.PremiumBotUser()}
        title := "Premium giveaway"
        description := fmt.Sprintf("Giveaway: %d winners, %d months of %s each.", form.Giveaway.Users, form.Giveaway.Months, branding.ProductName())
        if premiumGiveawayOptionIsStars(invoice.Option) {
                return &tg.PaymentsPaymentFormStars{
                        FormID: persisted.FormID, BotID: botID, Title: title,
                        Description: description,
                        Invoice: tg.Invoice{
                                Currency: domain.PremiumCurrencyStars,
                                Prices:   []tg.LabeledPrice{{Label: title, Amount: persisted.Amount}},
                        },
                        Users: tgUsersForViewer(userID, users),
                }, nil
        }
        return r.fiatStarsPaymentForm(ctx, userID, domain.StarsPurchaseForm{
                FormID: persisted.FormID, Currency: persisted.Currency, Amount: persisted.Amount,
        }, title, description, users), nil
}

// settlePremiumGiveawayFiat — фиатная оплата розыгрыша (sendPaymentForm).
func (r *Router) settlePremiumGiveawayFiat(ctx context.Context, userID, formID int64, invoice *tg.InputInvoicePremiumGiftCode) (tg.PaymentsPaymentResultClass, error) {
        if formID == 0 {
                return nil, formIDEmptyErr()
        }
        form, err := r.resolvePremiumGiveawayInvoice(ctx, userID, invoice)
        if err != nil {
                return nil, err
        }
        service, ok := r.deps.Stars.(starsPurchaseService)
        if !ok {
                return nil, notImplementedErr()
        }
        result, err := service.Purchase(ctx, domain.StarsPurchaseRequest{
                StarsPurchaseForm: domain.StarsPurchaseForm{
                        FormID: formID, Kind: domain.StarsPurchasePremiumGiveaway, BuyerUserID: userID,
                        Giveaway: form.Giveaway, Stars: form.Stars, Currency: form.Currency, Amount: form.Amount,
                },
                Date: int(r.clock.Now().Unix()), OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
                OriginSessionID: sessionIDOrZero(ctx),
        })
        if err != nil {
                if errors.Is(err, domain.ErrChannelInvalid) || errors.Is(err, domain.ErrChannelPrivate) ||
                        errors.Is(err, domain.ErrChannelWriteForbidden) || errors.Is(err, domain.ErrChannelAdminRequired) ||
                        errors.Is(err, domain.ErrMessageRandomIDDuplicate) {
                        return nil, channelInvalidErr(err)
                }
                return nil, starsPurchaseErr(err)
        }
        updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, result.ChannelSend, 0, newViewerPeerCache(r))
        if updates == nil {
                updates = &tg.Updates{Date: int(r.clock.Now().Unix())}
        }
        if !result.Duplicate {
                r.enqueueChannelMessageFanout(ctx, userID, result.ChannelSend, nil)
                r.pushChannelDiscussionUpdate(ctx, userID, result.ChannelSend.Discussion)
                // Квитанция об оплате в чате Premium Bot.
                r.sendPremiumBotPaymentReceipt(ctx, userID, form.Currency, form.Amount)
        }
        return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

// settlePremiumGiveawayStars — звёздная оплата розыгрыша (sendStarsForm).
func (r *Router) settlePremiumGiveawayStars(ctx context.Context, userID, formID int64, invoice *tg.InputInvoicePremiumGiftCode) (tg.PaymentsPaymentResultClass, error) {
        if formID == 0 {
                return nil, formIDEmptyErr()
        }
        form, err := r.resolvePremiumGiveawayInvoice(ctx, userID, invoice)
        if err != nil {
                return nil, err
        }
        if form.Currency != domain.PremiumCurrencyStars {
                return nil, tgerr.New(400, "PAYMENT_CREDENTIALS_INVALID")
        }
        service, ok := r.deps.Stars.(starsPurchaseService)
        if !ok {
                return nil, notImplementedErr()
        }
        result, err := service.Purchase(ctx, domain.StarsPurchaseRequest{
                StarsPurchaseForm: domain.StarsPurchaseForm{
                        FormID: formID, Kind: domain.StarsPurchasePremiumGiveaway, BuyerUserID: userID,
                        Giveaway: form.Giveaway, Stars: form.Stars, Currency: form.Currency, Amount: form.Amount,
                },
                Date: int(r.clock.Now().Unix()), OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
                OriginSessionID: sessionIDOrZero(ctx),
        })
        if err != nil {
                if errors.Is(err, domain.ErrChannelInvalid) || errors.Is(err, domain.ErrChannelPrivate) ||
                        errors.Is(err, domain.ErrChannelWriteForbidden) || errors.Is(err, domain.ErrChannelAdminRequired) ||
                        errors.Is(err, domain.ErrMessageRandomIDDuplicate) {
                        return nil, channelInvalidErr(err)
                }
                return nil, starsPurchaseErr(err)
        }
        updates := r.channelMessageUpdatesWithPeerCache(ctx, userID, result.ChannelSend, 0, newViewerPeerCache(r))
        if updates == nil {
                updates = &tg.Updates{Date: int(r.clock.Now().Unix())}
        }
        if !result.Duplicate {
                r.enqueueChannelMessageFanout(ctx, userID, result.ChannelSend, nil)
                r.pushChannelDiscussionUpdate(ctx, userID, result.ChannelSend.Discussion)
                appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyStars, result.Balance.Balance)
        }
        return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

// onPaymentsCheckGiftCode — payments.checkGiftCode: статус гифткода.
// Сначала проверяются коды команды /premium is_giftcode (раунд 60,
// premium_gift_codes), затем — коды розыгрышей и premium-бота (раунд 56,
// gift_codes).
func (r *Router) onPaymentsCheckGiftCode(ctx context.Context, req *tg.PaymentsCheckGiftCodeRequest) (*tg.PaymentsCheckedGiftCode, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if req == nil || req.Slug == "" {
                return nil, giftSlugInvalidErr()
        }
        // Раунд 60: коды, выпущенные командой /premium (is_giftcode=true).
        // Раунд 62: статус подарочной ссылки (payments.checkGiftCode) несёт
        // отправителя (from_id — создатель кода), нормализованные дни стикера
        // и дату выдачи; активированные коды — to_id/used_date.
        // Раунд 64: from_id/to_id — типизированные пиры «от»/«для» (пользователь
        // или канал; канал уходит в chats), точные дни (months*30 без диапазонов)
        // и via_giveaway для кодов-призов (as_prize → интерфейс «Подарочная
        // ссылка», скрин 2; персональные коды — «Вам подарили», скрин 1).
        if r.deps.Premium != nil {
                if premiumCode, found, findErr := r.deps.Premium.GiftCode(ctx, req.Slug); findErr == nil && found && premiumCode.Slug == req.Slug {
                        days := premiumCode.DurationDays
                        if days <= 0 {
                                days = domain.PremiumGiftStickerDays(premiumCode.Months)
                        }
                        out := &tg.PaymentsCheckedGiftCode{
                                Date: premiumCode.CreatedAt, Days: days,
                                Chats: []tg.ChatClass{}, Users: []tg.UserClass{},
                        }
                        // Раунд 65: пиры «от»/«для» и via_giveaway (таблица
                        // «Подарочной ссылки», скрин 2) рисуются клиентом только
                        // для кодов-призов (as_prize). Персональные коды
                        // (is_giftcode) показывают вид «Вам подарили» без таблицы
                        // (скрин 1): при выставленном from_id клиент рисует
                        // таблицу «От/Кому» даже без via_giveaway, поэтому
                        // персональным кодам from_id/to_id не отдаются вовсе.
                        if premiumCode.AsPrize {
                                out.ViaGiveaway = true
                                users := premiumGiftCodeUsers(premiumCode, userID)
                                fromPeer := domain.Peer{Type: domain.PeerTypeUser, ID: premiumCode.FromPeerID}
                                if premiumCode.FromPeerType == domain.PremiumPeerChannel {
                                        fromPeer.Type = domain.PeerTypeChannel
                                }
                                if fromPeer.ID > 0 {
                                        out.SetFromID(tgPeer(fromPeer))
                                        chat, chatOK := r.giftCodeChatProjection(ctx, userID, fromPeer)
                                        if chatOK {
                                                out.Chats = append(out.Chats, chat)
                                        } else if fromPeer.Type == domain.PeerTypeUser && !containsUserID(users, fromPeer.ID) {
                                                users = append(users, fromPeer.ID)
                                        }
                                } else if premiumCode.CreatedBy > 0 {
                                        out.SetFromID(tgPeer(domain.Peer{Type: domain.PeerTypeUser, ID: premiumCode.CreatedBy}))
                                        if !containsUserID(users, premiumCode.CreatedBy) {
                                                users = append(users, premiumCode.CreatedBy)
                                        }
                                }
                                // to_id по схеме — только id пользователя; назначенный
                                // получатель-канал отображается клиентом пустой строкой «Кому».
                                if premiumCode.ToPeerID > 0 && premiumCode.ToPeerType == domain.PremiumPeerUser {
                                        out.SetToID(premiumCode.ToPeerID)
                                        if !containsUserID(users, premiumCode.ToPeerID) {
                                                users = append(users, premiumCode.ToPeerID)
                                        }
                                }
                        }
                        if premiumCode.RedeemedBy > 0 {
                                out.SetUsedDate(premiumCode.RedeemedAt)
                                if premiumCode.AsPrize {
                                        out.SetToID(premiumCode.RedeemedBy)
                                }
                        }
                        out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, premiumGiftCodeUsers(premiumCode, userID)))
                        return out, nil
                }
        }
        if r.deps.GiftCodes == nil {
                return nil, notImplementedErr()
        }
        code, found, err := r.deps.GiftCodes.GiftCode(ctx, req.Slug)
        if err != nil {
                return nil, internalErr()
        }
        if !found {
                return nil, giftSlugInvalidErr()
        }
        if code.Used() {
                return nil, giftSlugExpiredErr()
        }
        out := &tg.PaymentsCheckedGiftCode{
                Date: code.CreatedAt, Days: code.Days,
                Chats: []tg.ChatClass{}, Users: []tg.UserClass{},
        }
        // Раунд 62: дни стикера нормализуются диапазоном месяцев — сырые дни
        // плана (например 7 месяцев = 210) клиент не знает и рисует зелёный.
        if code.Months > 0 {
                out.Days = domain.PremiumGiftStickerDays(code.Months)
        } else if code.Days > 0 {
                out.Days = domain.PremiumGiftStickerDays(code.Days / 30)
        }
        if code.ViaGiveaway {
                out.ViaGiveaway = true
        }
        if code.GiveawayMsgID > 0 {
                out.SetGiveawayMsgID(code.GiveawayMsgID)
                out.SetFromID(tgPeer(domain.Peer{Type: domain.PeerTypeChannel, ID: code.ChannelID}))
        } else if code.CreatorUserID > 0 {
                out.SetFromID(tgPeer(domain.Peer{Type: domain.PeerTypeUser, ID: code.CreatorUserID}))
        }
        if code.UsedByUserID > 0 {
                out.SetToID(code.UsedByUserID)
                out.SetUsedDate(code.UsedAt)
                if viewer, found, findErr := r.deps.Users.ByID(ctx, userID, code.UsedByUserID); findErr == nil && found {
                        out.Users = tgUsersForViewer(userID, []domain.User{viewer})
                }
        }
        return out, nil
}

// onPaymentsApplyGiftCode — payments.applyGiftCode: активация гифткода.
// Активировать могут только пользователи и служебные боты (обычные боты
// отклоняются). Раунд 62: активация при активной подписке больше не
// отклоняется (PREMIUM_SUB_ACTIVE_UNTIL) — срок гифткода прибавляется к
// действующей подписке (старт entitlement от max(now, premium_expires_at)).
func (r *Router) onPaymentsApplyGiftCode(ctx context.Context, req *tg.PaymentsApplyGiftCodeRequest) (tg.UpdatesClass, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if req == nil || req.Slug == "" {
                return nil, giftSlugInvalidErr()
        }
        if r.deps.GiftCodes == nil {
                return nil, notImplementedErr()
        }
        // Только пользователи и служебные боты.
        if r.userIsBot(ctx, userID) && !domain.IsSystemUserID(userID) {
                return nil, tgerr.New(400, "GIFTCODE_NOT_ALLOWED")
        }
        now := int(r.clock.Now().Unix())
        // Раунд 60: сначала пробуем код команды /premium (is_giftcode=true).
        // PREMIUM_GIFT_CODE_INVALID означает «в новом хранилище кода нет» —
        // падаем в легаси-хранилище розыгрышей/premium-бота.
        if r.deps.Premium != nil {
                entitlement, user, redeemErr := r.deps.Premium.RedeemGiftCode(ctx, domain.PremiumGiftCodeRedeemRequest{
                        Slug: req.Slug, RedeemBy: userID, Date: now,
                })
                switch {
                case redeemErr == nil:
                        _ = entitlement
                        r.invalidatePremiumUserCaches(ctx, user.ID)
                        r.invalidateRPCProjectionForUser(user.ID)
                        r.pushPremiumStatusUpdate(ctx, user)
                        updates := emptyGiftUpdates(int64(now))
                        // updateUser с продлённым premium — клиентам пересчитать статус.
                        updates.Updates = append(updates.Updates, &tg.UpdateUser{UserID: user.ID})
                        updates.Users = tgUsersForViewer(userID, []domain.User{user})
                        return updates, nil
                case errors.Is(redeemErr, domain.ErrPremiumGiftCodeRedeemed):
                        return nil, giftSlugExpiredErr()
                case errors.Is(redeemErr, domain.ErrPremiumRecipientInvalid):
                        return nil, tgerr.New(400, "GIFTCODE_NOT_ALLOWED")
                }
        }
        _, user, err := r.deps.GiftCodes.UseGiftCode(ctx, req.Slug, userID, now)
        if err != nil {
                switch {
                case errors.Is(err, domain.ErrGiftCodeUsed):
                        return nil, giftSlugExpiredErr()
                default:
                        return nil, giftSlugInvalidErr()
                }
        }
        r.invalidatePremiumUserCaches(ctx, user.ID)
        r.invalidateRPCProjectionForUser(user.ID)
        r.pushPremiumStatusUpdate(ctx, user)
        updates := emptyGiftUpdates(int64(now))
        // updateUser с продлённым premium — клиентам пересчитать статус.
        updates.Updates = append(updates.Updates, &tg.UpdateUser{UserID: user.ID})
        updates.Users = tgUsersForViewer(userID, []domain.User{user})
        return updates, nil
}

func giftSlugInvalidErr() error  { return tgerr.New(400, "GIFT_SLUG_INVALID") }
func giftSlugExpiredErr() error  { return tgerr.New(400, "GIFT_SLUG_EXPIRED") }

// premiumGiftCodeUsers lists the accounts worth projecting for a checked
// /premium gift code: the redeemer (if any) and the viewer itself.
func premiumGiftCodeUsers(code domain.PremiumGiftCode, viewerID int64) []int64 {
        ids := make([]int64, 0, 2)
        if code.RedeemedBy > 0 {
                ids = append(ids, code.RedeemedBy)
        }
        if viewerID > 0 && viewerID != code.RedeemedBy {
                ids = append(ids, viewerID)
        }
        return ids
}

// containsUserID — есть ли id в списке (раунд 62, проекция отправителя кода).
func containsUserID(ids []int64, id int64) bool {
        for _, candidate := range ids {
                if candidate == id {
                        return true
                }
        }
        return false
}

// giftCodeChatProjection проецирует пира «от» гифткода в вектор chats
// (пользователи уходят в users — возвращается false; каналы — полноценный
// объект tg.Channel, иначе клиент не сможет отрисовать строку «От» в
// «Подарочной ссылке»). best-effort: недоступный канал даёт false.
func (r *Router) giftCodeChatProjection(ctx context.Context, userID int64, peer domain.Peer) (tg.ChatClass, bool) {
        if peer.ID <= 0 {
                return nil, false
        }
        if peer.Type != domain.PeerTypeChannel || r.deps.Channels == nil {
                return nil, false
        }
        view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
        if err != nil {
                return nil, false
        }
        return tgChannelChatForView(userID, view), true
}
