package rpc

import (
        "context"
        "errors"
        "fmt"
        "hash/fnv"
        "strings"
        "time"

        "github.com/iamxvbaba/td/tg"
        "github.com/iamxvbaba/td/tgerr"

        "telesrv/internal/domain"
)

func (r *Router) starGiftTransferPaymentForm(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftTransfer) (tg.PaymentsPaymentFormClass, error) {
        target, to, err := r.starGiftPaidTransferTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        return &tg.PaymentsPaymentFormStarGift{FormID: starGiftLifecycleFormID("transfer", userID,
                target.ID, target.Owner.Type, target.Owner.ID, to.Type, to.ID, target.TransferStars, target.CanTransferAt),
                Invoice: tg.Invoice{Currency: "XTR", Prices: []tg.LabeledPrice{{Label: "Collectible gift transfer", Amount: target.TransferStars}}}}, nil
}

func (r *Router) sendStarGiftTransferForm(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceStarGiftTransfer) (tg.PaymentsPaymentResultClass, error) {
        target, to, err := r.starGiftPaidTransferTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        if err := r.ensureBotGiftAcquaintance(ctx, userID, to); err != nil {
                return nil, err
        }
        // Раунд 45: передача коллекционного подарка — подарочное действие в
        // отношении получателя: служебные аккаунты (USER_GIFT_UNAVAILABLE) и
        // боты (PEER_ID_INVALID) недоступны.
        if err := r.enforceGiftRecipientRules(ctx, userID, to); err != nil {
                return nil, err
        }
        wantFormID := starGiftLifecycleFormID("transfer", userID,
                target.ID, target.Owner.Type, target.Owner.ID, to.Type, to.ID, target.TransferStars, target.CanTransferAt)
        if formID == 0 || formID != wantFormID {
                return nil, starsFormAmountMismatchErr()
        }
        if r.deps.Stars != nil {
                if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
                        return nil, starsErr(err)
                }
        }
        recipientUnsaved, err := r.starGiftRecipientUnsaved(ctx, userID, to)
        if err != nil {
                return nil, err
        }
        result, err := r.deps.Gifts.Transfer(ctx, domain.StarGiftTransferRequest{ActorUserID: userID,
                Ref: domain.SavedStarGiftRef{Owner: target.Owner, MsgID: target.MsgID, SavedID: target.SavedID}, To: to,
                ChargeStars: target.TransferStars, FormID: formID, CommandKey: fmt.Sprintf("paid-transfer:%d:%d", target.ID, formID),
                Date: int(r.clock.Now().Unix()), RecipientUnsaved: recipientUnsaved,
                OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        r.invalidateStarGiftOwner(target.Owner)
        r.invalidateStarGiftOwner(to)
        return &tg.PaymentsPaymentResult{Updates: r.starGiftTransferUpdates(ctx, userID, result, false)}, nil
}

func (r *Router) starGiftPaidTransferTarget(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftTransfer) (domain.SavedStarGift, domain.Peer, error) {
        if inv == nil || r.deps.Gifts == nil {
                return domain.SavedStarGift{}, domain.Peer{}, starGiftInvalidErr()
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, inv.Stargift)
        if err != nil || !ok {
                return domain.SavedStarGift{}, domain.Peer{}, starGiftInvalidErr()
        }
        if err := r.checkStarGiftOwnerPermission(ctx, userID, ref.Owner); err != nil {
                return domain.SavedStarGift{}, domain.Peer{}, err
        }
        to, err := r.checkedDomainPeerFromInputPeer(ctx, userID, inv.ToID)
        if err != nil {
                return domain.SavedStarGift{}, domain.Peer{}, err
        }
        saved, found, err := r.deps.Gifts.GetSaved(ctx, ref)
        if err != nil {
                return domain.SavedStarGift{}, domain.Peer{}, internalErr()
        }
        if !found || saved.UniqueGiftID == 0 || !saved.LifecycleStatus.Live() || saved.TransferStars <= 0 || saved.Owner == to {
                return domain.SavedStarGift{}, domain.Peer{}, starGiftInvalidErr()
        }
        return saved, to, nil
}

func (r *Router) starGiftResalePaymentForm(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftResale) (tg.PaymentsPaymentFormClass, error) {
        gift, to, amount, err := r.starGiftResaleTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        currency := string(amount.Currency)
        return &tg.PaymentsPaymentFormStarGift{FormID: starGiftLifecycleFormID("resale", userID,
                gift.ID, gift.Owner.Type, gift.Owner.ID, to.Type, to.ID, amount.Currency, amount.Amount, gift.ResellVersion),
                Invoice: tg.Invoice{Currency: currency, Prices: []tg.LabeledPrice{{Label: "Collectible gift resale", Amount: amount.Amount}}}}, nil
}

func (r *Router) sendStarGiftResaleForm(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceStarGiftResale) (tg.PaymentsPaymentResultClass, error) {
        gift, to, amount, err := r.starGiftResaleTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        if err := r.ensureBotGiftAcquaintance(ctx, userID, to); err != nil {
                return nil, err
        }
        // Раунд 45: покупка на маркете — подарочное действие в отношении
        // ПРОДАВЦА (текущего владельца подарка): служебные аккаунты
        // (USER_GIFT_UNAVAILABLE) и боты (PEER_ID_INVALID) недоступны.
        if err := r.enforceGiftRecipientRules(ctx, userID, gift.Owner); err != nil {
                return nil, err
        }
        wantFormID := starGiftLifecycleFormID("resale", userID,
                gift.ID, gift.Owner.Type, gift.Owner.ID, to.Type, to.ID, amount.Currency, amount.Amount, gift.ResellVersion)
        if formID == 0 || formID != wantFormID {
                return nil, starsFormAmountMismatchErr()
        }
        if amount.Currency == domain.StarGiftCurrencyTON {
                if _, err := r.deps.Gifts.TonBalance(ctx, userID); err != nil {
                        return nil, internalErr()
                }
        } else if r.deps.Stars != nil {
                if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
                        return nil, starsErr(err)
                }
        }
        recipientUnsaved, err := r.starGiftRecipientUnsaved(ctx, userID, to)
        if err != nil {
                return nil, err
        }
        // Round 58: комментарий покупателя с маркета — inputInvoiceStarGiftResale.
        // message (layer 233). show_name=flags.2 → публичный комментарий; без флага
        // комментарий видит только получатель (карточка уходит с name_hidden).
        comment, commentEntities, commentPublic := resaleCommentFromInvoice(inv)
        result, err := r.deps.Gifts.PurchaseResale(ctx, domain.StarGiftResalePurchaseRequest{BuyerUserID: userID,
                Slug: gift.Slug, To: to, Amount: amount, FormID: formID,
                CommandKey: fmt.Sprintf("resale:%d:%d", gift.ID, formID),
                Date:       int(r.clock.Now().Unix()), RecipientUnsaved: recipientUnsaved,
                Comment: comment, CommentEntities: commentEntities, CommentPublic: commentPublic,
                OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        r.invalidateStarGiftOwner(gift.Owner)
        r.invalidateStarGiftOwner(to)
        return &tg.PaymentsPaymentResult{Updates: r.starGiftTransferUpdates(ctx, userID, result, amount.Currency == domain.StarGiftCurrencyTON)}, nil
}

// resaleCommentFromInvoice разбирает комментарий покупки подарка с маркета.
// Текст ограничивается MaxStarGiftMessageRunes (как 附言 обычного подарка),
// entity-разметка сохраняется для премиум-эмодзи.
func resaleCommentFromInvoice(inv *tg.InputInvoiceStarGiftResale) (string, []domain.MessageEntity, bool) {
	if inv == nil {
		return "", nil, false
	}
	text, ok := inv.GetMessage()
	if !ok || strings.TrimSpace(text.Text) == "" {
		return "", nil, false
	}
	return clampGiftMessage(text.Text), domainMessageEntitiesForViewer(0, text.Entities), inv.ShowName
}

func (r *Router) starGiftResaleTarget(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftResale) (domain.UniqueStarGift, domain.Peer, domain.StarGiftAmount, error) {
        if inv == nil || r.deps.Gifts == nil || strings.TrimSpace(inv.Slug) == "" {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, starGiftInvalidErr()
        }
        gift, found, err := r.deps.Gifts.UniqueBySlug(ctx, inv.Slug)
        if err != nil {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, internalErr()
        }
        if !found || gift.ResellAmount == nil || gift.Burned || gift.OwnerAddress != "" {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, starGiftInvalidErr()
        }
        // Вайтлист disallow_resell (раунд 20): покупать улучшенный экземпляр на
        // маркете могут только пользователи из allowed_buyers; остальным
        // STARGIFT_RESELL_NOT_ALLOWED возвращается уже на этапе формы покупки.
        if info := r.getGiftWhitelistData(ctx, gift.GiftID, userID); info.HasWhitelist && info.DisallowResell && !info.Allowed {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, stargiftResellNotAllowedErr()
        }
        to, err := r.checkedDomainPeerFromInputPeer(ctx, userID, inv.ToID)
        if err != nil {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, err
        }
        // Эквивалентные цены рынка: листинг в звёздах оплачивается звёздами или
        // TON (серверный эквивалент от курса), листинг в TON (resale_ton_only) —
        // только нанотонами; звёздный эквивалент при этом показывается клиенту.
        pay := domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: gift.ResellStars}
        if inv.Ton {
                pay = domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: gift.ResellTon}
        } else if gift.ResellAmount.Currency != domain.StarGiftCurrencyStars {
                // Листинг «только TON» нельзя оплатить звёздами.
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, starGiftInvalidErr()
        }
        if pay.Amount <= 0 || gift.Owner == to {
                return domain.UniqueStarGift{}, domain.Peer{}, domain.StarGiftAmount{}, starGiftInvalidErr()
        }
        return gift, to, pay, nil
}

func (r *Router) starGiftAuctionBidPaymentForm(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftAuctionBid) (tg.PaymentsPaymentFormClass, error) {
        if inv == nil {
                return nil, starGiftInvalidErr()
        }

        // Ставки ограничены записью в gift_whitelists: не-вайтлист пользователю
        // ставку совершить нельзя (STARGIFT_USAGE_LIMITED), при этом сам аукцион
        // и его статус остаются доступны для просмотра.
        if info := r.getGiftWhitelistData(ctx, inv.GiftID, userID); info.HasWhitelist && !info.Allowed {
                return nil, stargiftUsageLimitedErr()
        }

        state, peer, delta, err := r.starGiftAuctionBidTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }

        return &tg.PaymentsPaymentFormStarGift{
                FormID: starGiftLifecycleFormID("auction", userID, state.Gift.ID, peer.Type, peer.ID, inv.BidAmount, state.Version),
                Invoice: tg.Invoice{
                        Currency: "XTR",
                        Prices:   []tg.LabeledPrice{{Label: "Auction bid", Amount: delta}},
                },
        }, nil
}

func (r *Router) sendStarGiftAuctionBidForm(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceStarGiftAuctionBid) (tg.PaymentsPaymentResultClass, error) {
        if inv == nil {
                return nil, starGiftInvalidErr()
        }

        // Ставки ограничены записью в gift_whitelists: не-вайтлист пользователю
        // ставку совершить нельзя (STARGIFT_USAGE_LIMITED), при этом сам аукцион
        // и его статус остаются доступны для просмотра.
        if info := r.getGiftWhitelistData(ctx, inv.GiftID, userID); info.HasWhitelist && !info.Allowed {
                return nil, stargiftUsageLimitedErr()
        }

        state, peer, _, err := r.starGiftAuctionBidTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }

        wantFormID := starGiftLifecycleFormID("auction", userID,
                state.Gift.ID, peer.Type, peer.ID, inv.BidAmount, state.Version)
        if formID == 0 || formID != wantFormID {
                return nil, starsFormAmountMismatchErr()
        }

        if r.deps.Stars != nil {
                if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
                        return nil, starsErr(err)
                }
        }

        message := ""
        if text, ok := inv.GetMessage(); ok {
                message = clampGiftMessage(text.Text)
        }

        newState, balance, err := r.deps.Gifts.BidAuction(ctx, domain.StarGiftAuctionBidRequest{
                UserID: userID, GiftID: inv.GiftID, Peer: peer, BidAmount: inv.BidAmount,
                HideName: inv.HideName, Message: message, UpdateBid: inv.UpdateBid,
                FormID: formID, Date: int(r.clock.Now().Unix()),
        })
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }

        updates := emptyGiftUpdates(r.clock.Now().Unix())
        updates.Updates = append(updates.Updates,
                &tg.UpdateStarGiftAuctionState{GiftID: inv.GiftID, State: tgStarGiftAuctionState(newState)},
                &tg.UpdateStarGiftAuctionUserState{GiftID: inv.GiftID, UserState: tgStarGiftAuctionUserState(newState.UserState)})
        appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyStars, balance.Balance)

        return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

func (r *Router) starGiftAuctionBidTarget(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftAuctionBid) (domain.StarGiftAuction, domain.Peer, int64, error) {
        if inv == nil || r.deps.Gifts == nil || inv.GiftID <= 0 || inv.BidAmount <= 0 {
                return domain.StarGiftAuction{}, domain.Peer{}, 0, starGiftInvalidErr()
        }
        if err := r.checkGiftWhitelist(ctx, userID, inv.GiftID); err != nil {
                return domain.StarGiftAuction{}, domain.Peer{}, 0, err
        }
        state, err := r.deps.Gifts.AuctionState(ctx, userID, inv.GiftID, "", int(r.clock.Now().Unix()))
        if err != nil {
                return domain.StarGiftAuction{}, domain.Peer{}, 0, starGiftLifecycleErr(err)
        }
        oldAmount := state.UserState.BidAmount
        peer := domain.Peer{Type: domain.PeerTypeUser, ID: userID}
        if inv.UpdateBid {
                // Раунд 31 (официальные клиенты, документация api/auctions): при
                // update_bid=true клиент вправе ДОПОЛНИТЬ инвойс peer/message/
                // hide_name — Android GiftAuctionController.sendBid всегда
                // прикладывает AuctionBidSheet.Params (AuctionWearingSheet шлёт
                // hide_name=true, SendGiftSheet — peer+message), tdesktop
                // PlaceAuctionBid передаёт peer+message, когда форма отправки
                // подарка открыта с деталями. Официальный сервер такие поля
                // принимает, поэтому отклонять инвойс (STARGIFT_INVALID)
                // нельзя.
                //
                // АКТИВНАЯ ставка: получатель/сообщение/анонимность существующей
                // ставки не меняются («the value cannot be changed for existing
                // bids») — поля инвойса игнорируются, используется прежний
                // bid_peer.
                if oldAmount <= 0 || !state.UserState.BidActive && !state.UserState.Returned {
                        return domain.StarGiftAuction{}, domain.Peer{}, 0, starGiftInvalidErr()
                }
                if state.UserState.BidActive {
                        peer = state.UserState.BidPeer
                } else {
                        // ВОЗВРАЩЁННАЯ ставка (перебита и снята с аукциона,
                        // звёзды возвращены): повторное участие документировано
                        // как «новая ставка», при этом клиенты всё равно шлют
                        // update_bid=true, потому что bid_amount в user_state
                        // сохраняется. Атрибуты берутся из инвойса (как у новой
                        // ставки); стор для неактивной строки применяет
                        // EXCLUDED-значения. Без peer в инвойсе — прежний
                        // получатель (чистое увеличение из bid box).
                        if inputPeer, ok := inv.GetPeer(); ok {
                                peer, err = r.checkedDomainPeerFromInputPeer(ctx, userID, inputPeer)
                                if err != nil {
                                        return domain.StarGiftAuction{}, domain.Peer{}, 0, err
                                }
                        } else {
                                peer = state.UserState.BidPeer
                        }
                }
        } else {
                // Раунд 21 (исправление): новую ставку блокирует только АКТИВНАЯ
                // ставка того же пользователя. Возвращённая ставка (перебита и
                // возвращена на границе раунда, starGiftAuctionUserState.returned)
                // повторному участию не мешает — иначе перебитый участник не мог
                // предложить новую сумму до конца аукциона (STARGIFT_INVALID).
                if state.UserState.BidActive {
                        return domain.StarGiftAuction{}, domain.Peer{}, 0, starGiftInvalidErr()
                }
                if inputPeer, ok := inv.GetPeer(); ok {
                        peer, err = r.checkedDomainPeerFromInputPeer(ctx, userID, inputPeer)
                        if err != nil {
                                return domain.StarGiftAuction{}, domain.Peer{}, 0, err
                        }
                }
        }
        if peer.Type == domain.PeerTypeChannel {
                if err := r.checkStarGiftOwnerPermission(ctx, userID, peer); err != nil {
                        return domain.StarGiftAuction{}, domain.Peer{}, 0, err
                }
        }
        // Раунд 20 (исправление): нижняя граница ставки — MinBidAmount состояния,
        // который теперь гарантированно равен максимуму из min_bid_amount записи и
        // «топ-1 + 1» (см. loadStarGiftAuction): ставка, равная топ-1, отклоняется,
        // минимально допустимая — топ-ставка, увеличенная на 1. Для пользователя с
        // собственной АКТИВНОЙ ставкой пол дополнительно поднимается до «своя
        // ставка + 1» (повторная ставка строго выше своей собственной); ставка,
        // возвращённая на границе раунда, пол не поднимает — это новая ставка.
        minimum := state.MinBidAmount
        if state.UserState.BidActive && state.UserState.MinBidAmount > minimum {
                minimum = state.UserState.MinBidAmount
        }
        // Сравнение с собственной суммой — только для активной ставки: у
        // возвращённой ставки звёзды уже вернулись, и новая ставка списывается
        // целиком независимо от прежней суммы.
        if inv.BidAmount < minimum || state.UserState.BidActive && inv.BidAmount <= oldAmount {
                return domain.StarGiftAuction{}, domain.Peer{}, 0, starGiftInvalidErr()
        }
        // К доплате предъявляется только зарезервированная (активная) ставка:
        // для возвращённой ставки сумма списывается полностью.
        reserved := int64(0)
        if state.UserState.BidActive {
                reserved = oldAmount
        }
        return state, peer, inv.BidAmount - reserved, nil
}

func (r *Router) starGiftPrepaidUpgradePaymentForm(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftPrepaidUpgrade) (tg.PaymentsPaymentFormClass, error) {
        owner, target, price, err := r.starGiftPrepaidUpgradeTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        if err := r.ensureBotGiftAcquaintance(ctx, userID, owner); err != nil {
                return nil, err
        }
        // Раунд 45: предоплата улучшения чужого подарка — подарочное действие в
        // отношении владельца подарка: служебные аккаунты и боты недоступны.
        if err := r.enforceGiftRecipientRules(ctx, userID, owner); err != nil {
                return nil, err
        }
        formID := starGiftLifecycleFormID("prepay-upgrade", userID, owner.Type, owner.ID, target.ID, inv.Hash, price)
        return &tg.PaymentsPaymentFormStarGift{FormID: formID,
                Invoice: tg.Invoice{Currency: "XTR", Prices: []tg.LabeledPrice{{Label: "Prepaid collectible gift upgrade", Amount: price}}}}, nil
}

func (r *Router) sendStarGiftPrepaidUpgradeForm(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceStarGiftPrepaidUpgrade) (tg.PaymentsPaymentResultClass, error) {
        if inv == nil || r.deps.Gifts == nil || formID == 0 {
                return nil, starGiftInvalidErr()
        }
        owner, target, price, targetErr := r.starGiftPrepaidUpgradeTarget(ctx, userID, inv)
        commandKey := fmt.Sprintf("prepay-upgrade:%s:%d", strings.TrimSpace(inv.Hash), formID)
        if targetErr == nil {
                if formID != starGiftLifecycleFormID("prepay-upgrade", userID, owner.Type, owner.ID, target.ID, inv.Hash, price) {
                        return nil, starsFormAmountMismatchErr()
                }
        } else {
                var err error
                owner, err = r.checkedDomainPeerFromInputPeer(ctx, userID, inv.Peer)
                if err != nil {
                        return nil, err
                }
                price = 0 // accepted only by the store's exact replay path
        }
        // Раунд 46: предоплата улучшения чужого подарка — тоже подарочная операция.
        if err := r.ensureBotGiftAcquaintance(ctx, userID, owner); err != nil {
                return nil, err
        }
        // Раунд 45: служебные аккаунты и боты недоступны как получатели.
        if err := r.enforceGiftRecipientRules(ctx, userID, owner); err != nil {
                return nil, err
        }
        if r.deps.Stars != nil {
                if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
                        return nil, starsErr(err)
                }
        }
        result, err := r.deps.Gifts.PrepayUpgrade(ctx, domain.StarGiftPrepaidUpgradeRequest{PayerUserID: userID,
                Owner: owner, Hash: strings.TrimSpace(inv.Hash), ChargeStars: price, FormID: formID, CommandKey: commandKey,
                Date: int(r.clock.Now().Unix()), OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        updates := r.starGiftSendUpdates(ctx, userID, result.Send)
        appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyStars, result.Balance.Balance)
        r.invalidateStarGiftOwner(owner)
        return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

func (r *Router) starGiftPrepaidUpgradeTarget(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftPrepaidUpgrade) (domain.Peer, domain.SavedStarGift, int64, error) {
        if inv == nil || r.deps.Gifts == nil || strings.TrimSpace(inv.Hash) == "" {
                return domain.Peer{}, domain.SavedStarGift{}, 0, starGiftInvalidErr()
        }
        owner, err := r.checkedDomainPeerFromInputPeer(ctx, userID, inv.Peer)
        if err != nil {
                return domain.Peer{}, domain.SavedStarGift{}, 0, err
        }
        target, price, err := r.deps.Gifts.PrepaidUpgradeTarget(ctx, owner, strings.TrimSpace(inv.Hash))
        if err != nil {
                return domain.Peer{}, domain.SavedStarGift{}, 0, starGiftLifecycleErr(err)
        }
        return owner, target, price, nil
}

func (r *Router) starGiftDropDetailsPaymentForm(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftDropOriginalDetails) (tg.PaymentsPaymentFormClass, error) {
        target, err := r.starGiftDropDetailsTarget(ctx, userID, inv)
        if err != nil {
                return nil, err
        }
        formID := starGiftLifecycleFormID("drop-details", userID, target.ID, target.UniqueGiftID, target.DropOriginalDetailsStars)
        return &tg.PaymentsPaymentFormStarGift{FormID: formID,
                Invoice: tg.Invoice{Currency: "XTR", Prices: []tg.LabeledPrice{{Label: "Remove collectible gift original details", Amount: target.DropOriginalDetailsStars}}}}, nil
}

func (r *Router) sendStarGiftDropDetailsForm(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceStarGiftDropOriginalDetails) (tg.PaymentsPaymentResultClass, error) {
        if inv == nil || r.deps.Gifts == nil || formID == 0 {
                return nil, starGiftInvalidErr()
        }
        ref, ok, refErr := r.starGiftRefFromInput(ctx, userID, inv.Stargift)
        if refErr != nil || !ok {
                return nil, starGiftInvalidErr()
        }
        target, targetErr := r.starGiftDropDetailsTarget(ctx, userID, inv)
        charge := int64(0)
        if targetErr == nil {
                charge = target.DropOriginalDetailsStars
                if formID != starGiftLifecycleFormID("drop-details", userID, target.ID, target.UniqueGiftID, charge) {
                        return nil, starsFormAmountMismatchErr()
                }
        }
        if r.deps.Stars != nil {
                if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
                        return nil, starsErr(err)
                }
        }
        result, err := r.deps.Gifts.DropOriginalDetails(ctx, domain.StarGiftDropOriginalDetailsRequest{UserID: userID,
                Ref: ref, ChargeStars: charge, FormID: formID, CommandKey: fmt.Sprintf("drop-details:%s:%s:%d", ref.Owner.Type, starGiftRefValue(ref), formID),
                Date: int(r.clock.Now().Unix())})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        updates := emptyGiftUpdates(r.clock.Now().Unix())
        appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyStars, result.Balance.Balance)
        r.invalidateStarGiftOwner(ref.Owner)
        return &tg.PaymentsPaymentResult{Updates: updates}, nil
}

func (r *Router) starGiftDropDetailsTarget(ctx context.Context, userID int64, inv *tg.InputInvoiceStarGiftDropOriginalDetails) (domain.SavedStarGift, error) {
        if inv == nil || r.deps.Gifts == nil {
                return domain.SavedStarGift{}, starGiftInvalidErr()
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, inv.Stargift)
        if err != nil || !ok {
                return domain.SavedStarGift{}, starGiftInvalidErr()
        }
        if err := r.checkStarGiftOwnerPermission(ctx, userID, ref.Owner); err != nil {
                return domain.SavedStarGift{}, err
        }
        target, found, err := r.deps.Gifts.GetSaved(ctx, ref)
        if err != nil {
                return domain.SavedStarGift{}, internalErr()
        }
        if !found || !target.LifecycleStatus.Live() || target.UniqueGiftID <= 0 || target.DropOriginalDetailsStars <= 0 {
                return domain.SavedStarGift{}, starGiftInvalidErr()
        }
        return target, nil
}

func starGiftLifecycleFormID(kind string, values ...any) int64 {
        h := fnv.New64a()
        _, _ = h.Write([]byte("telesrv:star-gift:" + kind + ":v1"))
        for _, value := range values {
                _, _ = fmt.Fprintf(h, ":%v", value)
        }
        id := int64(h.Sum64() & 0x7fffffffffffffff)
        if id == 0 {
                return 1
        }
        return id
}

func (r *Router) onPaymentsCheckCanSendGift(ctx context.Context, req *tg.PaymentsCheckCanSendGiftRequest) (tg.PaymentsCheckCanSendGiftResultClass, error) {
        if req == nil || req.GiftID <= 0 || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, _ := r.currentUserID(ctx)

        info := r.getGiftWhitelistData(ctx, req.GiftID, userID)

        if info.Hidden && !info.Allowed {
                return nil, starGiftInvalidErr()
        }

        gift, found, err := r.deps.Gifts.GiftByID(ctx, req.GiftID)
        if err != nil {
                return nil, internalErr()
        }
        if !found {
                return nil, starGiftInvalidErr()
        }

        now := int(r.clock.Now().Unix())

        if gift.LockedUntilDate > now {
                isWhitelisted := info.HasWhitelist && info.Allowed

                if !isWhitelisted {
                        if gift.Auction {
                                return &tg.PaymentsCheckCanSendGiftResultOk{}, nil
                        }

                        unlockTime := time.Unix(int64(gift.LockedUntilDate), 0).Format("02/01/2006 15:04")
                        reasonText := fmt.Sprintf("Этот подарок будет доступен %s.", unlockTime)

                        return &tg.PaymentsCheckCanSendGiftResultFail{
                                Reason: tg.TextWithEntities{Text: reasonText},
                        }, nil
                }
        }

        if gift.SoldOut || (gift.Limited && gift.AvailabilityRemains <= 0) {
                return &tg.PaymentsCheckCanSendGiftResultFail{Reason: tg.TextWithEntities{Text: "This gift is sold out."}}, nil
        }

        // Исчерпанный персональный лимит (starGift.limited_per_user): клиент
        // получает Fail с тем же текстом, что показывает по ошибке
        // STARGIFT_USER_USAGE_LIMITED при отправке, — «Вы отправили уже {число}
        // таких подарков, это максимальное количество».
        if gift.LimitedPerUser && gift.PerUserTotal > 0 {
                if usage, ok := r.deps.Gifts.(starGiftUserUsageSource); ok {
                        counts, err := usage.UserPurchaseCounts(ctx, userID, []int64{gift.ID})
                        if err == nil && counts[gift.ID] >= gift.PerUserTotal {
                                reasonText := fmt.Sprintf("Вы отправили уже %d таких подарков, это максимальное количество.", gift.PerUserTotal)
                                return &tg.PaymentsCheckCanSendGiftResultFail{Reason: tg.TextWithEntities{Text: reasonText}}, nil
                        }
                }
        }

        return &tg.PaymentsCheckCanSendGiftResultOk{}, nil
}

func (r *Router) onPaymentsGetUniqueStarGiftValueInfo(ctx context.Context, req *tg.PaymentsGetUniqueStarGiftValueInfoRequest) (*tg.PaymentsUniqueStarGiftValueInfo, error) {
        if req == nil || strings.TrimSpace(req.Slug) == "" || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        unique, found, err := r.deps.Gifts.UniqueBySlug(ctx, req.Slug)
        if err != nil {
                return nil, internalErr()
        }
        if !found {
                return nil, starGiftInvalidErr()
        }
        info, err := r.deps.Gifts.ValueInfo(ctx, unique.ID)
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        out := &tg.PaymentsUniqueStarGiftValueInfo{Currency: info.Currency, Value: info.Value,
                InitialSaleDate: info.InitialSaleDate, InitialSaleStars: info.InitialSaleStars,
                InitialSalePrice: info.InitialSalePrice}
        if info.ValueIsAverage {
                out.SetValueIsAverage(true)
        }
        if info.LastSaleDate > 0 {
                out.SetLastSaleDate(info.LastSaleDate)
                out.SetLastSalePrice(info.LastSalePrice)
        }
        if info.FloorPrice > 0 {
                out.SetFloorPrice(info.FloorPrice)
        }
        if info.AveragePrice > 0 {
                out.SetAveragePrice(info.AveragePrice)
        }
        out.SetListedCount(info.ListedCount)
        return out, nil
}

func (r *Router) onPaymentsGetResaleStarGifts(ctx context.Context, req *tg.PaymentsGetResaleStarGiftsRequest) (*tg.PaymentsResaleStarGifts, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        filter := domain.StarGiftResaleFilter{GiftID: req.GiftID, SortByPrice: req.SortByPrice, SortByNum: req.SortByNum,
                ForCraft: req.ForCraft, StarsOnly: req.StarsOnly, Offset: req.Offset, Limit: req.Limit}
        if filter.Limit <= 0 {
                filter.Limit = domain.MaxSavedStarGiftsLimit
        }
        if attributes, ok := req.GetAttributes(); ok {
                for _, attribute := range attributes {
                        switch value := attribute.(type) {
                        case *tg.StarGiftAttributeIDModel:
                                if value != nil && value.DocumentID > 0 {
                                        filter.ModelIDs = append(filter.ModelIDs, value.DocumentID)
                                }
                        case *tg.StarGiftAttributeIDPattern:
                                if value != nil && value.DocumentID > 0 {
                                        filter.PatternIDs = append(filter.PatternIDs, value.DocumentID)
                                }
                        case *tg.StarGiftAttributeIDBackdrop:
                                if value != nil && value.BackdropID > 0 {
                                        filter.BackdropIDs = append(filter.BackdropIDs, int64(value.BackdropID))
                                }
                        default:
                                return nil, starGiftInvalidErr()
                        }
                }
        }
        page, err := r.deps.Gifts.ListResale(ctx, filter)
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        viewerID, _, _ := r.currentUserID(ctx)
        out := &tg.PaymentsResaleStarGifts{Count: page.Count, Gifts: make([]tg.StarGiftClass, 0, len(page.Gifts)),
                Users: []tg.UserClass{}, Chats: []tg.ChatClass{}}
        userIDs, channelIDs := make([]int64, 0), make([]int64, 0)
        // Вайтлисты страницы одной пачкой: при disallow_resell не-вайтлист зритель
        // не получает offer_min_stars (кнопку «Предложить сделку») для подарков
        // этой страницы (раунд 20).
        giftIDs := make([]int64, 0, len(page.Gifts))
        for _, gift := range page.Gifts {
                giftIDs = append(giftIDs, gift.GiftID)
        }
        whitelists := r.giftWhitelistInfos(ctx, giftIDs, viewerID)
        for _, gift := range page.Gifts {
                projected := tgUniqueStarGiftForViewer(gift, viewerID)
                if info, ok := whitelists[gift.GiftID]; ok && info.HasWhitelist && info.DisallowResell && !info.Allowed {
                        hideUniqueGiftOfferFlag(projected)
                }
                out.Gifts = append(out.Gifts, projected)
                if gift.Owner.Type == domain.PeerTypeUser {
                        userIDs = append(userIDs, gift.Owner.ID)
                } else if gift.Owner.Type == domain.PeerTypeChannel {
                        channelIDs = append(channelIDs, gift.Owner.ID)
                }
                // Раунд 28: карточка маркета несёт starGiftAttributeOriginalDetails с
                // recipient_id (всегда) и sender_id (если оригинальное имя не скрыто).
                // Клиент разрешает эти peer'ы через users-вектор этого ответа: без них
                // в сетке маркета у каждого экземпляра «Аноним» и нет иконки
                // оригинального отправителя.
                if gift.KeepOriginalDetails {
                        if gift.OriginalFromUserID != 0 && !gift.OriginalNameHidden {
                                userIDs = append(userIDs, gift.OriginalFromUserID)
                        }
                        if gift.OriginalOwner.Type == domain.PeerTypeUser && gift.OriginalOwner.ID != 0 {
                                userIDs = append(userIDs, gift.OriginalOwner.ID)
                        }
                }
        }
        if page.NextOffset != "" {
                out.SetNextOffset(page.NextOffset)
        }
        out.Users = tgUsersForViewer(viewerID, r.domainUsersForIDs(ctx, viewerID, uniqueInt64(userIDs)))
        out.Chats = r.tgChatsForChannelIDs(ctx, viewerID, uniqueInt64(channelIDs))
        if attributesHash, requested := req.GetAttributesHash(); requested {
                preview, found, previewErr := r.deps.Gifts.CollectiblePreview(ctx, req.GiftID)
                if previewErr != nil {
                        return nil, internalErr()
                }
                if found {
                        hash := int64(preview.Revision)
                        // payments.resaleStarGifts shares one flags bit (flags.1) between
                        // attributes and attributes_hash, so the layer 228 wire encoder
                        // rejects any response with the bit set while attributes is nil
                        // ("malformed canonical value: explicit flag has nil interface
                        // field attributes"). Fill the vector and the hash together and
                        // only when the client's cached hash is stale; when the hashes
                        // match, leave both fields unset so the client reuses its cached
                        // attributes and pagination via next_offset keeps working.
                        if attributesHash != hash {
                                attributes := make([]tg.StarGiftAttributeClass, 0, len(preview.Models)+len(preview.Patterns)+len(preview.Backdrops))
                                for _, attribute := range preview.Models {
                                        attributes = append(attributes, tgStarGiftAttribute(attribute))
                                }
                                for _, attribute := range preview.Patterns {
                                        attributes = append(attributes, tgStarGiftAttribute(attribute))
                                }
                                for _, attribute := range preview.Backdrops {
                                        attributes = append(attributes, tgStarGiftAttribute(attribute))
                                }
                                out.SetAttributes(attributes)
                                out.SetAttributesHash(hash)
                        }
                }
        }
        return out, nil
}

func (r *Router) onPaymentsUpdateStarGiftPrice(ctx context.Context, req *tg.PaymentsUpdateStarGiftPriceRequest) (tg.UpdatesClass, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, req.Stargift)
        if err != nil || !ok {
                return nil, starGiftInvalidErr()
        }
        if err := r.checkStarGiftOwnerPermission(ctx, userID, ref.Owner); err != nil {
                return nil, err
        }
        var amount *domain.StarGiftAmount
        switch value := req.ResellAmount.(type) {
        case *tg.StarsAmount:
                if value == nil || value.Amount < 0 || value.Nanos != 0 {
                        return nil, starGiftInvalidErr()
                }
                if value.Amount > 0 {
                        amount = &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: value.Amount}
                }
        case *tg.StarsTonAmount:
                if value == nil || value.Amount < 0 {
                        return nil, starGiftInvalidErr()
                }
                if value.Amount > 0 {
                        amount = &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: value.Amount}
                }
        default:
                return nil, starGiftInvalidErr()
        }
        if _, err := r.deps.Gifts.SetListing(ctx, domain.StarGiftListingRequest{ActorUserID: userID, Ref: ref,
                Amount: amount, Date: int(r.clock.Now().Unix())}); err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        r.invalidateStarGiftOwner(ref.Owner)
        return emptyGiftUpdates(r.clock.Now().Unix()), nil
}

func (r *Router) onPaymentsTransferStarGift(ctx context.Context, req *tg.PaymentsTransferStarGiftRequest) (tg.UpdatesClass, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, req.Stargift)
        if err != nil || !ok {
                return nil, starGiftInvalidErr()
        }
        if err := r.checkStarGiftOwnerPermission(ctx, userID, ref.Owner); err != nil {
                return nil, err
        }
        to, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.ToID)
        if err != nil {
                return nil, err
        }
        recipientUnsaved, err := r.starGiftRecipientUnsaved(ctx, userID, to)
        if err != nil {
                return nil, err
        }
        now := int(r.clock.Now().Unix())
        result, err := r.deps.Gifts.Transfer(ctx, domain.StarGiftTransferRequest{ActorUserID: userID, Ref: ref, To: to,
                CommandKey: fmt.Sprintf("free:%s:%d:%s:%s:%d", ref.Owner.Type, ref.Owner.ID, starGiftRefValue(ref), to.Type, to.ID),
                Date:       now, RecipientUnsaved: recipientUnsaved,
                OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        r.invalidateStarGiftOwner(ref.Owner)
        r.invalidateStarGiftOwner(to)
        return r.starGiftTransferUpdates(ctx, userID, result, false), nil
}

// onPaymentsGetStarGiftWithdrawalURL 处理 canonical payments.getStarGiftWithdrawalUrl
// (Layer 232+)：请求携带 account.getTmpPassword 签发的临时密码证明，而不是 SRP。
func (r *Router) onPaymentsGetStarGiftWithdrawalURL(ctx context.Context, req *tg.PaymentsGetStarGiftWithdrawalURLRequest) (*tg.PaymentsStarGiftWithdrawalURL, error) {
        if req == nil || r.deps.Gifts == nil || r.deps.Account == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if !r.consumeTmpPassword(userID, req.TmpPassword) {
                return nil, tmpPasswordInvalidErr()
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, req.Stargift)
        if err != nil || !ok || ref.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: userID}) {
                return nil, starGiftInvalidErr()
        }
        withdrawal, err := r.deps.Gifts.Withdraw(ctx, domain.StarGiftWithdrawalRequest{UserID: userID, Ref: ref, Date: int(r.clock.Now().Unix())})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        return &tg.PaymentsStarGiftWithdrawalURL{URL: withdrawal.URL}, nil
}

// onPaymentsGetStarGiftWithdrawalURLLegacy 处理历史 payments.getStarGiftWithdrawalUrl
// (#d06e93a8，Layer ≤231 wire)：仍然携带 SRP 证明，服务器按 SRP 校验。
func (r *Router) onPaymentsGetStarGiftWithdrawalURLLegacy(ctx context.Context, req *tg.PaymentsGetStarGiftWithdrawalURLLegacyRequest) (*tg.PaymentsStarGiftWithdrawalURL, error) {
        if req == nil || r.deps.Gifts == nil || r.deps.Account == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if err := r.deps.Account.CheckPassword(ctx, userID, domainPasswordCheck(req.Password)); err != nil {
                return nil, passwordErr(err)
        }
        ref, ok, err := r.starGiftRefFromInput(ctx, userID, req.Stargift)
        if err != nil || !ok || ref.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: userID}) {
                return nil, starGiftInvalidErr()
        }
        withdrawal, err := r.deps.Gifts.Withdraw(ctx, domain.StarGiftWithdrawalRequest{UserID: userID, Ref: ref, Date: int(r.clock.Now().Unix())})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        return &tg.PaymentsStarGiftWithdrawalURL{URL: withdrawal.URL}, nil
}

func (r *Router) onPaymentsSendStarGiftOffer(ctx context.Context, req *tg.PaymentsSendStarGiftOfferRequest) (tg.UpdatesClass, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        owner, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
        if err != nil {
                return nil, err
        }
        price, ok := domainStarGiftAmount(req.Price)
        if !ok {
                return nil, starGiftInvalidErr()
        }
        now := int(r.clock.Now().Unix())
        // Раунд 45: предложение о покупке — подарочное действие в отношении
        // владельца коллекционного подарка: служебные аккаунты
        // (USER_GIFT_UNAVAILABLE) и боты (PEER_ID_INVALID) недоступны.
        // Раунд 46: бот предлагает только «знакомым» владельцам.
        if err := r.ensureBotGiftAcquaintance(ctx, userID, owner); err != nil {
                return nil, err
        }
        if err := r.enforceGiftRecipientRules(ctx, userID, owner); err != nil {
                return nil, err
        }
        result, err := r.deps.Gifts.SendOffer(ctx, domain.StarGiftOfferRequest{BuyerUserID: userID,
                Owner: owner, Slug: req.Slug, Price: price, Duration: req.Duration, RandomID: req.RandomID, Date: now,
                OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        updates := r.starGiftSendUpdates(ctx, userID, result.Send)
        appendStarGiftBalanceUpdate(updates, price.Currency, result.Balance.Balance)
        return updates, nil
}

func (r *Router) onPaymentsResolveStarGiftOffer(ctx context.Context, req *tg.PaymentsResolveStarGiftOfferRequest) (tg.UpdatesClass, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        now := int(r.clock.Now().Unix())
        // Раунд 45: флаг saved уникального подарка, переданного по принятому
        // офферу, следует настройкам конфиденциальности покупателя
        // (privacyKeyStarGiftsAutoSave + исключения). Покупатель известен только
        // внутри агрегата, поэтому передаётся функция оценки.
        unsavedFor := func(buyerUserID int64) bool {
                unsaved, err := r.starGiftRecipientUnsaved(ctx, userID, domain.Peer{Type: domain.PeerTypeUser, ID: buyerUserID})
                if err != nil {
                        return false
                }
                return unsaved
        }
        result, err := r.deps.Gifts.ResolveOffer(ctx, domain.StarGiftResolveOfferRequest{OwnerUserID: userID,
                OfferMsgID: req.OfferMsgID, Decline: req.Decline, Date: now, OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
                OriginSessionID: sessionIDOrZero(ctx), RecipientUnsavedFor: unsavedFor})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        updates := r.starGiftSendUpdates(ctx, userID, result.Send)
        if !req.Decline {
                if result.Offer.Price.Currency == domain.StarGiftCurrencyTON {
                        balance, _ := r.deps.Gifts.TonBalance(ctx, userID)
                        appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyTON, balance)
                } else if r.deps.Stars != nil {
                        balance, balanceErr := r.deps.Stars.GetBalance(ctx, userID)
                        if balanceErr == nil {
                                appendStarGiftBalanceUpdate(updates, domain.StarGiftCurrencyStars, balance.Balance)
                        }
                }
        }
        return updates, nil
}

func (r *Router) onPaymentsGetCraftStarGifts(ctx context.Context, req *tg.PaymentsGetCraftStarGiftsRequest) (*tg.PaymentsSavedStarGifts, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        page, err := r.deps.Gifts.ListCraft(ctx, userID, req.GiftID, req.Offset, req.Limit)
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        return r.tgSavedStarGiftsResponse(ctx, userID, page.Gifts, page.Count, page.NextOffset)
}

func (r *Router) onPaymentsCraftStarGift(ctx context.Context, req *tg.PaymentsCraftStarGiftRequest) (tg.UpdatesClass, error) {
        if req == nil || r.deps.Gifts == nil || len(req.Stargift) < 1 || len(req.Stargift) > 4 {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        refs := make([]domain.SavedStarGiftRef, 0, len(req.Stargift))
        commandParts := make([]string, 0, len(req.Stargift))
        seenSavedIDs := make(map[int64]struct{}, len(req.Stargift))
        for _, input := range req.Stargift {
                ref, ok, err := r.starGiftRefFromInput(ctx, userID, input)
                if err != nil || !ok || ref.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: userID}) {
                        return nil, starGiftInvalidErr()
                }
                saved, found, err := r.deps.Gifts.GetSaved(ctx, ref)
                if err != nil {
                        return nil, internalErr()
                }
                if !found || saved.ID <= 0 || saved.Owner != ref.Owner {
                        return nil, starGiftInvalidErr()
                }
                if _, duplicate := seenSavedIDs[saved.ID]; duplicate {
                        return nil, starGiftInvalidErr()
                }
                seenSavedIDs[saved.ID] = struct{}{}
                refs = append(refs, ref)
                // Official wire identities (user msg id, channel saved id or collectible
                // slug) identify one durable aggregate and therefore one idempotency key.
                commandParts = append(commandParts, fmt.Sprint(saved.ID))
        }
        result, err := r.deps.Gifts.Craft(ctx, domain.StarGiftCraftRequest{UserID: userID, Refs: refs,
                CommandKey: "rpc:" + strings.Join(commandParts, ","), Date: int(r.clock.Now().Unix()),
                OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx)})
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        r.invalidateRPCProjectionForUser(userID)
        updates := emptyGiftUpdates(r.clock.Now().Unix())
        if result.Success {
                updates = r.starGiftSendUpdates(ctx, userID, result.Send)
        }
        sourceUpdates := make([]tg.UpdateClass, 0, len(result.SourceEdits))
        for _, edit := range result.SourceEdits {
                if edit.UserID != userID {
                        continue
                }
                if update := tgOtherUpdateFromEvent(edit.Event); update != nil {
                        sourceUpdates = append(sourceUpdates, update)
                        updates.Users = append(updates.Users, r.usersForMessageUpdate(ctx, userID, edit.Message)...)
                        updates.Chats = append(updates.Chats, r.chatsForMessageUpdate(ctx, userID, edit.Message)...)
                        if edit.Event.Date > updates.Date {
                                updates.Date = edit.Event.Date
                        }
                }
        }
        // Craft source edits reserve pts before the crafted output message, so keep
        // them first in the immediate response as well. Other sessions receive the
        // same durable edit events through outbox/difference.
        updates.Updates = append(sourceUpdates, updates.Updates...)
        if !result.Success {
                updates.Updates = append(updates.Updates, &tg.UpdateStarGiftCraftFail{})
        }
        return updates, nil
}

func (r *Router) onPaymentsGetStarGiftAuctionState(ctx context.Context, req *tg.PaymentsGetStarGiftAuctionStateRequest) (*tg.PaymentsStarGiftAuctionState, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        var giftID int64
        var slug string
        switch value := req.Auction.(type) {
        case *tg.InputStarGiftAuction:
                if value != nil {
                        giftID = value.GiftID
                }
        case *tg.InputStarGiftAuctionSlug:
                if value != nil {
                        slug = value.Slug
                }
        default:
                return nil, starGiftInvalidErr()
        }
        state, err := r.deps.Gifts.AuctionState(ctx, userID, giftID, slug, int(r.clock.Now().Unix()))
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        // Скрытые (gift_hidden) аукционы не открываются ни по gift_id, ни по slug —
        // проверка выполняется после резолва подарка, чтобы покрыть и slug-ссылки.
        if info := r.getGiftWhitelistData(ctx, state.Gift.ID, userID); info.Hidden && !info.Allowed {
                return nil, starGiftInvalidErr()
        }
        stateClass := tgStarGiftAuctionState(state)
        if !state.Finished && req.Version == state.Version {
                stateClass = &tg.StarGiftAuctionStateNotModified{}
        }
        return &tg.PaymentsStarGiftAuctionState{Gift: tgStarGift(state.Gift), State: stateClass,
                UserState: tgStarGiftAuctionUserState(state.UserState), Timeout: 30, Users: r.auctionUsers(ctx, userID, state), Chats: []tg.ChatClass{}}, nil
}

func (r *Router) onPaymentsGetStarGiftActiveAuctions(ctx context.Context, req *tg.PaymentsGetStarGiftActiveAuctionsRequest) (tg.PaymentsStarGiftActiveAuctionsClass, error) {
        if req == nil {
                return nil, starGiftInvalidErr()
        }
        if r.deps.Gifts == nil {
                return &tg.PaymentsStarGiftActiveAuctions{Auctions: []tg.StarGiftActiveAuctionState{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{}}, nil
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        states, err := r.deps.Gifts.ActiveAuctions(ctx, userID, int(r.clock.Now().Unix()))
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        out := &tg.PaymentsStarGiftActiveAuctions{Auctions: make([]tg.StarGiftActiveAuctionState, 0, len(states)), Users: []tg.UserClass{}, Chats: []tg.ChatClass{}}
        userIDs := make([]int64, 0)
        for _, state := range states {
                out.Auctions = append(out.Auctions, tg.StarGiftActiveAuctionState{Gift: tgStarGift(state.Gift),
                        State: tgStarGiftAuctionState(state), UserState: tgStarGiftAuctionUserState(state.UserState)})
                userIDs = append(userIDs, state.TopBidders...)
        }
        out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, uniqueInt64(userIDs)))
        return out, nil
}

func (r *Router) onPaymentsGetStarGiftAuctionAcquiredGifts(ctx context.Context, req *tg.PaymentsGetStarGiftAuctionAcquiredGiftsRequest) (*tg.PaymentsStarGiftAuctionAcquiredGifts, error) {
        if req == nil || r.deps.Gifts == nil {
                return nil, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        items, err := r.deps.Gifts.AuctionAcquired(ctx, userID, req.GiftID)
        if err != nil {
                return nil, starGiftLifecycleErr(err)
        }
        out := &tg.PaymentsStarGiftAuctionAcquiredGifts{Gifts: make([]tg.StarGiftAuctionAcquiredGift, 0, len(items)),
                Users: []tg.UserClass{}, Chats: []tg.ChatClass{}}
        userIDs, channelIDs := make([]int64, 0), make([]int64, 0)
        for _, item := range items {
                gift := tg.StarGiftAuctionAcquiredGift{NameHidden: item.NameHidden, Peer: tgPeer(item.Peer), Date: item.Date,
                        BidAmount: item.BidAmount, Round: item.Round, Pos: item.Pos}
                if item.Message != "" {
                        gift.SetMessage(tg.TextWithEntities{Text: item.Message})
                }
                if item.GiftNum > 0 {
                        gift.SetGiftNum(item.GiftNum)
                }
                out.Gifts = append(out.Gifts, gift)
                if item.Peer.Type == domain.PeerTypeUser {
                        userIDs = append(userIDs, item.Peer.ID)
                } else {
                        channelIDs = append(channelIDs, item.Peer.ID)
                }
        }
        out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, uniqueInt64(userIDs)))
        out.Chats = r.tgChatsForChannelIDs(ctx, userID, uniqueInt64(channelIDs))
        return out, nil
}

func (r *Router) onPaymentsToggleChatStarGiftNotifications(ctx context.Context, req *tg.PaymentsToggleChatStarGiftNotificationsRequest) (bool, error) {
        if req == nil || r.deps.Gifts == nil || r.deps.Channels == nil {
                return false, starGiftInvalidErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return false, internalErr()
        }
        peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
        if err != nil || peer.Type != domain.PeerTypeChannel {
                return false, peerIDInvalidErr()
        }
        if err := r.checkStarGiftOwnerPermission(ctx, userID, peer); err != nil {
                return false, err
        }
        if err := r.deps.Gifts.SetNotifications(ctx, userID, peer.ID, req.Enabled); err != nil {
                return false, starGiftLifecycleErr(err)
        }
        return true, nil
}

func tgStarGiftAuctionState(state domain.StarGiftAuction) tg.StarGiftAuctionStateClass {
        if state.Finished {
                out := &tg.StarGiftAuctionStateFinished{StartDate: state.StartDate, EndDate: state.EndDate, AveragePrice: state.AveragePrice}
                if state.ListedCount > 0 {
                        out.SetListedCount(state.ListedCount)
                }
                return out
        }
        levels := make([]tg.AuctionBidLevel, 0, len(state.BidLevels))
        for _, level := range state.BidLevels {
                levels = append(levels, tg.AuctionBidLevel{Pos: level.Pos, Amount: level.Amount, Date: level.Date})
        }
        // Раунд 20/21: вектор раундов в компактном официальном формате. Каждый
        // элемент покрывает отрезок последовательных раундов с одинаковыми
        // настройками (num .. next.num-1): клиент показывает «Раунды X-N: {время}
        // каждый» для обычных отрезков и «Раунд X: {время} + {окно} на поздние
        // ставки для топ-N» через starGiftAuctionRoundExtendable для настроенных
        // раундов с продлением. Для раундов без значения в round_durations действует
        // round_duration; при NULL-jsonb вектор — одна запись на весь аукцион
        // (официальная семантика). Защитный потолок ограничивает размер ответа при
        // вырожденно большом total_rounds (supply/gifts_per_round).
        totalRounds := state.TotalRounds
        if totalRounds > 2000 {
                totalRounds = 2000
        }
        rounds := make([]tg.StarGiftAuctionRoundClass, 0, totalRounds)
        for round := 1; round <= totalRounds; {
                duration := state.RoundDurationFor(round)
                extend, hasExtend := state.RoundExtends[round]
                extendable := hasExtend && extend.WindowSeconds > 0 && extend.TopBidders > 0
                last := round
                for last+1 <= totalRounds {
                        nextDuration := state.RoundDurationFor(last + 1)
                        nextExtend, nextHasExtend := state.RoundExtends[last+1]
                        nextExtendable := nextHasExtend && nextExtend.WindowSeconds > 0 && nextExtend.TopBidders > 0
                        if nextDuration != duration || nextExtendable != extendable {
                                break
                        }
                        if extendable && nextExtend != extend {
                                break
                        }
                        last++
                }
                if extendable {
                        rounds = append(rounds, &tg.StarGiftAuctionRoundExtendable{Num: round, Duration: duration,
                                ExtendTop: extend.TopBidders, ExtendWindow: extend.WindowSeconds})
                } else {
                        rounds = append(rounds, &tg.StarGiftAuctionRound{Num: round, Duration: duration})
                }
                round = last + 1
        }
        return &tg.StarGiftAuctionState{Version: state.Version, StartDate: state.StartDate, EndDate: state.EndDate,
                MinBidAmount: state.MinBidAmount, BidLevels: levels, TopBidders: state.TopBidders,
                NextRoundAt: state.NextRoundAt, LastGiftNum: state.LastGiftNum, GiftsLeft: state.GiftsLeft,
                CurrentRound: state.CurrentRound, TotalRounds: state.TotalRounds,
                Rounds: rounds}
}

func tgStarGiftAuctionUserState(state domain.StarGiftAuctionUserState) tg.StarGiftAuctionUserState {
        out := tg.StarGiftAuctionUserState{AcquiredCount: state.AcquiredCount}
        if state.Returned {
                out.SetReturned(true)
        }
        if state.BidAmount > 0 {
                out.SetBidAmount(state.BidAmount)
                out.SetBidDate(state.BidDate)
                // Персональный пол отдаётся только для АКТИВНОЙ ставки («своя
                // ставка + 1»). У возвращённой ставки персонального пола нет:
                // min_bid_amount со значением 0 официальный клиент трактует как
                // «минимум 0», ломая валидацию новой ставки.
                if state.MinBidAmount > 0 {
                        out.SetMinBidAmount(state.MinBidAmount)
                }
                out.SetBidPeer(tgPeer(state.BidPeer))
        }
        return out
}

func (r *Router) auctionUsers(ctx context.Context, viewerID int64, state domain.StarGiftAuction) []tg.UserClass {
        ids := append([]int64(nil), state.TopBidders...)
        if state.UserState.BidPeer.Type == domain.PeerTypeUser {
                ids = append(ids, state.UserState.BidPeer.ID)
        }
        return tgUsersForViewer(viewerID, r.domainUsersForIDs(ctx, viewerID, uniqueInt64(ids)))
}

func (r *Router) starGiftSendUpdates(ctx context.Context, viewerID int64, send domain.SendPrivateTextResult) *tg.Updates {
        message, event := send.SenderMessage, send.SenderEvent
        if send.RecipientMessage.OwnerUserID == viewerID {
                message, event = send.RecipientMessage, send.RecipientEvent
        } else if send.SenderMessage.OwnerUserID != viewerID {
                return emptyGiftUpdates(r.clock.Now().Unix())
        }
        if message.ID <= 0 {
                return emptyGiftUpdates(r.clock.Now().Unix())
        }
        users := r.usersForMessageUpdate(ctx, viewerID, message)
        chats := r.chatsForMessageUpdate(ctx, viewerID, message)
        return tgPrivateMessageUpdates(event, message, 0, false, users, chats)
}

func (r *Router) starGiftTransferUpdates(ctx context.Context, viewerID int64, result domain.StarGiftTransferResult, ton bool) *tg.Updates {
        updates := r.starGiftSendUpdates(ctx, viewerID, result.Send)
        currency := domain.StarGiftCurrencyStars
        if ton {
                currency = domain.StarGiftCurrencyTON
        }
        appendStarGiftBalanceUpdate(updates, currency, result.Balance.Balance)
        return updates
}

func appendStarGiftBalanceUpdate(updates *tg.Updates, currency domain.StarGiftCurrency, balance int64) {
        if updates == nil {
                return
        }
        var amount tg.StarsAmountClass = &tg.StarsAmount{Amount: balance}
        if currency == domain.StarGiftCurrencyTON {
                amount = &tg.StarsTonAmount{Amount: balance}
        }
        updates.Updates = append(updates.Updates, &tg.UpdateStarsBalance{Balance: amount})
}

func emptyGiftUpdates(date int64) *tg.Updates {
        return &tg.Updates{Updates: []tg.UpdateClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{}, Date: int(date)}
}

func (r *Router) checkStarGiftOwnerPermission(ctx context.Context, userID int64, owner domain.Peer) error {
        if owner == (domain.Peer{Type: domain.PeerTypeUser, ID: userID}) {
                return nil
        }
        if owner.Type != domain.PeerTypeChannel || r.deps.Channels == nil {
                return peerIDInvalidErr()
        }
        view, err := r.deps.Channels.ResolveChannel(ctx, userID, owner.ID)
        if err != nil {
                return channelInvalidErr(err)
        }
        if view.Self.Role == domain.ChannelRoleCreator || view.Self.Role == domain.ChannelRoleAdmin && view.Self.AdminRights.PostMessages {
                return nil
        }
        return tgerr.New(400, "CHAT_ADMIN_REQUIRED")
}

func (r *Router) invalidateStarGiftOwner(owner domain.Peer) {
        if owner.Type == domain.PeerTypeUser {
                r.invalidateRPCProjectionForUser(owner.ID)
        } else if owner.Type == domain.PeerTypeChannel {
                r.invalidateRPCProjectionForChannel(owner.ID)
        }
}

func starGiftRefValue(ref domain.SavedStarGiftRef) string {
        if ref.Slug != "" {
                return "slug:" + strings.ToLower(strings.TrimSpace(ref.Slug))
        }
        if ref.Owner.Type == domain.PeerTypeChannel {
                return fmt.Sprintf("saved:%d", ref.SavedID)
        }
        return fmt.Sprintf("msg:%d", ref.MsgID)
}

func uniqueInt64(values []int64) []int64 {
        seen := make(map[int64]struct{}, len(values))
        out := make([]int64, 0, len(values))
        for _, value := range values {
                if value <= 0 {
                        continue
                }
                if _, ok := seen[value]; ok {
                        continue
                }
                seen[value] = struct{}{}
                out = append(out, value)
        }
        return out
}

func starGiftLifecycleErr(err error) error {
        switch {
        case errors.Is(err, domain.ErrStarGiftFormExpired):
                return formExpiredErr()
        case errors.Is(err, domain.ErrStarGiftFormPurposeInvalid):
                return purposeInvalidErr()
        case errors.Is(err, domain.ErrStarGiftFormAmountMismatch):
                return starsFormAmountMismatchErr()
        case errors.Is(err, domain.ErrStarsInsufficient):
                return tgerr.New(400, "BALANCE_TOO_LOW")
        case errors.Is(err, domain.ErrPremiumRequired):
                return tgerr.New(400, "PREMIUM_ACCOUNT_REQUIRED")
        case errors.Is(err, domain.ErrStarGiftOfferExpired):
                return tgerr.New(400, "STARGIFT_OFFER_EXPIRED")
        case errors.Is(err, domain.ErrStarGiftOwnerInvalid):
                return tgerr.New(400, "STARGIFT_OWNER_INVALID")
        // Раунд 20: серверные ограничения маркета — документированные коды
        // sendStarGiftOffer плюс пользовательский код для покупки с маркета.
        case errors.Is(err, domain.ErrStarGiftOfferNotAllowed):
                return stargiftOfferNotAllowedErr()
        case errors.Is(err, domain.ErrStarGiftResaleNotAllowed):
                return stargiftResellNotAllowedErr()
        case errors.Is(err, domain.ErrStarGiftResalePriceTooLow):
                return resellPriceTooFewErr()
        case errors.Is(err, domain.ErrStarGiftResalePriceTooHigh):
                return resellPriceTooMuchErr()
        case errors.Is(err, domain.ErrStarGiftWithdrawalUnavailable):
                return tgerr.New(400, "STARGIFT_WITHDRAWAL_UNAVAILABLE")
        case errors.Is(err, domain.ErrStarGiftUserLimit):
                // Документация payments.sendStarsForm: «STARGIFT_USER_USAGE_LIMITED:
                // You've reached the starGift.limited_per_user limit, you can't buy any
                // more gifts of this type». Клиент по этому коду показывает
                // «Вы отправили уже {число} таких подарков, это максимальное количество».
                return tgerr.New(400, "STARGIFT_USER_USAGE_LIMITED")
        case errors.Is(err, domain.ErrStarGiftCraftUnavailable):
                return tgerr.New(400, "STARGIFT_CRAFT_UNAVAILABLE")
        case errors.Is(err, domain.ErrStarGiftNotFound), errors.Is(err, domain.ErrStarGiftResaleUnavailable),
                errors.Is(err, domain.ErrStarGiftTransferUnavailable), errors.Is(err, domain.ErrStarGiftOfferInvalid),
                errors.Is(err, domain.ErrStarGiftAuctionUnavailable),
                errors.Is(err, domain.ErrStarGiftUnavailable), errors.Is(err, domain.ErrStarGiftInvalid),
                errors.Is(err, domain.ErrStarGiftCollectibleUnavailable):
                return starGiftInvalidErr()
        default:
                return internalErr()
        }
}
