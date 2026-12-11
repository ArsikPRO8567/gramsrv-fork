package rpc

import (
        "strings"
        "time"

        "github.com/iamxvbaba/td/tg"

        "telesrv/internal/domain"
)

func tgMessagesMessages(viewerUserID int64, list domain.MessageList) tg.MessagesMessagesClass {
        messages := make([]tg.MessageClass, 0, len(list.Messages))
        for _, msg := range list.Messages {
                if item := tgMessage(msg); item != nil {
                        messages = append(messages, item)
                }
        }
        users := tgUsersForViewer(viewerUserID, list.Users)
        if list.Count > len(messages) {
                return &tg.MessagesMessagesSlice{
                        Count:    list.Count,
                        Messages: messages,
                        Users:    users,
                }
        }
        return &tg.MessagesMessages{
                Messages: messages,
                Users:    users,
        }
}

func tgMessage(m domain.Message) tg.MessageClass {
        peer := tgPeer(m.Peer)
        if peer == nil || m.ID == 0 {
                return nil
        }
        if action := tgMessageServiceAction(m); action != nil {
                msg := &tg.MessageService{
                        Out:         m.Out,
                        MediaUnread: m.MediaUnread,
                        Silent:      m.Silent,
                        ID:          m.ID,
                        PeerID:      peer,
                        Date:        m.Date,
                        Action:      action,
                        // Раунд 23: официальные серверы разрешают реакции на сервисные
                        // сообщения (дампы 185743/198247/198254/88848/168414 несут
                        // reactions_are_possible=true). Флаг включает в клиентах кнопку
                        // реакций; хранение реакций на сервисных сообщениях работает
                        // штатно, как на обычных.
                        ReactionsArePossible: true,
                }
                if from := tgPeer(m.From); from != nil {
                        msg.FromID = from
                }
                if reply := tgMessageReplyHeader(m); reply != nil {
                        msg.SetReplyTo(reply)
                }
                if m.TTLPeriod > 0 {
                        msg.SetTTLPeriod(m.TTLPeriod)
                }
                if reactions := tgMessageReactions(m.OwnerUserID, m.Reactions); reactions != nil {
                        msg.SetReactions(*reactions)
                }
                return msg
        }
        msg := &tg.Message{
                Out:         m.Out,
                MediaUnread: m.MediaUnread,
                ID:          m.ID,
                PeerID:      peer,
                Date:        m.Date,
                Message:     m.Body,
                Entities:    tgMessageEntities(m.Entities),
        }
        if m.EditDate != 0 {
                msg.SetEditDate(m.EditDate)
        }
        if m.HideEdited {
                msg.SetEditHide(true)
        }
        if m.Silent {
                msg.SetSilent(true)
        }
        if m.NoForwards {
                msg.SetNoforwards(true)
        }
        if m.Pinned {
                msg.SetPinned(true)
        }
        if reply := tgMessageReplyHeader(m); reply != nil {
                msg.SetReplyTo(reply)
        }
        if fwd := tgMessageFwdHeader(m.Forward); fwd != nil {
                msg.SetFwdFrom(*fwd)
        }
        // self-chat 消息恒带 saved_peer_id（收藏夹子会话分组键）：TDesktop 不做
        // 本地 fwd 推导，缺失会把转发消息错归 My Notes。
        if m.SavedPeer.ID != 0 {
                if saved := tgPeer(m.SavedPeer); saved != nil {
                        msg.SetSavedPeerID(saved)
                }
        }
        if from := tgPeer(m.From); from != nil {
                msg.FromID = from
        }
        if m.ViaBotID != 0 {
                msg.SetViaBotID(m.ViaBotID)
        }
        if m.GroupedID != 0 {
                msg.SetGroupedID(m.GroupedID)
        }
        // 消息特效（私聊专属）：非零则下发，客户端据此播放一次动画。
        if m.Effect != 0 {
                msg.SetEffect(m.Effect)
        }
        // Раунд 37: платные сообщения в личных чатах — бейдж "оплачено N Stars"
        // видят обе стороны (message.paid_message_stars). Ветка была утрачена при
        // переписывании convert_messages.go в «server fixes 12» и восстановлена в
        // раунде 54 — без неё у платных сообщений пропадает индикатор оплаты.
        if m.PaidMessageStars > 0 {
                msg.SetPaidMessageStars(m.PaidMessageStars)
        }
        if !m.Media.IsZero() {
                msg.SetMedia(tgMessageMedia(m.Media))
                // invert_media 是 message 级标志，但存于媒体快照（免消息表列）：仅当有媒体时投影。
                if m.Media.InvertMedia {
                        msg.SetInvertMedia(true)
                }
        }
        // reply_markup（bot reply/inline keyboard）：仅普通 tg.Message 携带（service 消息不带）。
        if markup := tgReplyMarkup(m.ReplyMarkup); markup != nil {
                msg.SetReplyMarkup(markup)
        }
        if rich := mustTGRichMessage(m.RichMessage); rich != nil {
                msg.SetRichMessage(*rich)
        }
        if m.TTLPeriod > 0 {
                msg.SetTTLPeriod(m.TTLPeriod)
        }
        if reactions := tgMessageReactions(m.OwnerUserID, m.Reactions); reactions != nil {
                msg.SetReactions(*reactions)
        }
        return msg
}

func tgMessageServiceAction(msg domain.Message) tg.MessageActionClass {
        m := msg.Media
        if m == nil || m.Kind != domain.MessageMediaKindService || m.ServiceAction == nil {
                return nil
        }
        switch m.ServiceAction.Kind {
        case domain.MessageServiceActionHistoryClear:
                return &tg.MessageActionHistoryClear{}
        case domain.MessageServiceActionSuggestProfilePhoto:
                if m.ServiceAction.Photo == nil || m.ServiceAction.Photo.ID == 0 {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionSuggestProfilePhoto{Photo: tgPhoto(*m.ServiceAction.Photo)}
        case domain.MessageServiceActionPinMessage:
                return &tg.MessageActionPinMessage{}
        case domain.MessageServiceActionSetChatTheme:
                if action := m.ServiceAction.ChatThemeUniqueGift; action != nil && action.Gift.ID != 0 {
                        return &tg.MessageActionSetChatTheme{
                                Theme: tgUniqueGiftChatTheme(action.Gift),
                        }
                }
                return &tg.MessageActionSetChatTheme{
                        Theme: &tg.ChatTheme{Emoticon: m.ServiceAction.ChatThemeEmoticon},
                }
        case domain.MessageServiceActionNoForwardsToggle:
                action := m.ServiceAction.NoForwards
                if action == nil {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionNoForwardsToggle{
                        PrevValue: action.PrevValue,
                        NewValue:  action.NewValue,
                }
        case domain.MessageServiceActionNoForwardsRequest:
                action := m.ServiceAction.NoForwards
                if action == nil {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionNoForwardsRequest{
                        Expired:   action.Expired || (action.ExpiresAt > 0 && int(time.Now().Unix()) >= action.ExpiresAt),
                        PrevValue: action.PrevValue,
                        NewValue:  action.NewValue,
                }
        case domain.MessageServiceActionPhoneCall:
                if m.ServiceAction.Call == nil {
                        return &tg.MessageActionEmpty{}
                }
                action := &tg.MessageActionPhoneCall{
                        Video:  m.ServiceAction.Call.Video,
                        CallID: m.ServiceAction.Call.CallID,
                }
                if reason := tgPhoneCallDiscardReason(domain.PhoneCallDiscardReason(m.ServiceAction.Call.Reason)); reason != nil {
                        action.SetReason(reason)
                }
                if m.ServiceAction.Call.Duration > 0 {
                        action.SetDuration(m.ServiceAction.Call.Duration)
                }
                return action
        case domain.MessageServiceActionConferenceCall:
                c := m.ServiceAction.ConferenceCall
                if c == nil {
                        return &tg.MessageActionEmpty{}
                }
                action := &tg.MessageActionConferenceCall{
                        Missed: c.Missed,
                        Active: c.Active,
                        Video:  c.Video,
                        CallID: c.CallID,
                }
                if c.Duration > 0 {
                        action.SetDuration(c.Duration)
                }
                if len(c.OtherParticipants) > 0 {
                        peers := tgPeerList(c.OtherParticipants)
                        if len(peers) > 0 {
                                action.SetOtherParticipants(peers)
                        }
                }
                return action
        case domain.MessageServiceActionBotAllowed:
                allowed := m.ServiceAction.BotAllowed
                if allowed == nil {
                        return &tg.MessageActionBotAllowed{}
                }
                return &tg.MessageActionBotAllowed{
                        AttachMenu:  allowed.AttachMenu,
                        FromRequest: allowed.FromRequest,
                        Domain:      allowed.Domain,
                }
        case domain.MessageServiceActionWebViewDataSent:
                data := m.ServiceAction.WebViewData
                if data == nil {
                        return &tg.MessageActionEmpty{}
                }
                if msg.Out {
                        return &tg.MessageActionWebViewDataSent{Text: data.ButtonText}
                }
                return &tg.MessageActionWebViewDataSentMe{
                        Text: data.ButtonText,
                        Data: data.Data,
                }
        case domain.MessageServiceActionRequestedPeer:
                shared := m.ServiceAction.RequestedPeer
                if shared == nil {
                        return &tg.MessageActionEmpty{}
                }
                // Round52: обе стороны приватного диалога получают ОДИН конструктор
                // messageActionRequestedPeer#31518e9b. Раньше исходящая копия (msg.Out)
                // кодировалась как messageActionRequestedPeerSentMe#93b31848, который
                // клиент OwpenGram не знает: TLParseException "can't parse magic
                // 93b31848 in TLRPC$MessageAction" ронял разбор ВСЕЙ пачки ответа —
                // updates.getDifference на старте и messages.getHistory диалога
                // (см. клиентский лог 28_11_2026_02_39_32, FATAL-стектрейсы) — а вместе
                // с пачкой терялись все объекты users/chats и результаты RPC, идущие
                // следом в том же чтении сокета. Обратная сторона (бот) парсит
                // messageActionRequestedPeer стабильно, поэтому универсальный
                // конструктор безопасен для обеих сторон. Различие "вы отправили /
                // вам отправили" на отображении строки не сказывается: пиров клиент
                // восстанавливает из векторов message.users/chats.
                return &tg.MessageActionRequestedPeer{
                        ButtonID: shared.ButtonID,
                        Peers:    tgPeerList(shared.Peers),
                }
        case domain.MessageServiceActionStarGift:
                return tgMessageActionStarGiftForViewer(m.ServiceAction.StarGift, msg.OwnerUserID)
        case domain.MessageServiceActionGiftStars:
                // Раунд 55: формат продуктивного сервера — currency=USD в центах,
                // crypto-пара TON в нанотонах (flags.0) как цена в заголовке,
                // stars — количество звёзд, transaction_id (flags.1) — привязка
                // к транзакции леджера. Без crypto-пары клиент рисовал
                // «gift worth XTR N».
                // Раунд 56: stars=0 легален для чисто TON-подарка — выдача TON
                // использует messageActionGiftStars с crypto-парой: заголовок
                // клиента «[пользователь] отправил(а) Вам подарок стоимостью
                // N TON (~ $X)» собирается из ActionGiftInbound с un1=отправитель,
                // чего messageActionGiftTon дать не может (фиксированная строка
                // ActionGiftTonInbound без имени). Требование stars>0 снято при
                // заданной crypto-паре.
                action := m.ServiceAction.GiftStars
                if action == nil || action.Currency == "" || action.Amount <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                if action.Stars <= 0 && (action.CryptoCurrency == "" || action.CryptoAmount <= 0) {
                        return &tg.MessageActionEmpty{}
                }
                out := &tg.MessageActionGiftStars{
                        Currency: action.Currency,
                        Amount:   action.Amount,
                        Stars:    action.Stars,
                }
                if action.CryptoCurrency != "" && action.CryptoAmount > 0 {
                        out.SetCryptoCurrency(action.CryptoCurrency)
                        out.SetCryptoAmount(action.CryptoAmount)
                }
                // Telegram only exposes the provider transaction id to the receiver.
                if !msg.Out && action.TransactionID != "" {
                        out.SetTransactionID(action.TransactionID)
                }
                return out
        case domain.MessageServiceActionGiftTon:
                // messageActionGiftTon#a8a3c699 (раунд 54): TON-грант от системного
                // отправителя 777000. Клиент рендерит "sent you a gift for N TON
                // (~ $X)" — цена считается по crypto-полям (всегда заданы), фиат
                // Currency/Amount — эквивалент для скобок.
                action := m.ServiceAction.GiftTon
                if action == nil || action.CryptoCurrency == "" || action.CryptoAmount <= 0 || action.Currency == "" || action.Amount <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                out := &tg.MessageActionGiftTon{
                        Currency:       action.Currency,
                        Amount:         action.Amount,
                        CryptoCurrency: action.CryptoCurrency,
                        CryptoAmount:   action.CryptoAmount,
                }
                if !msg.Out && action.TransactionID != "" {
                        out.SetTransactionID(action.TransactionID)
                }
                return out
        case domain.MessageServiceActionStarGiftUnique:
                // Раунд 20: проекция с учётом зрителя — владелец не видит
                // offer_min_stars (кнопку «Предложить сделку») ни на одном экране
                // своего подарка, включая анимацию улучшения.
                return tgMessageActionStarGiftUnique(m.ServiceAction.StarGiftUnique, msg.OwnerUserID)
        case domain.MessageServiceActionStarGiftOffer:
                action := m.ServiceAction.StarGiftOffer
                if action == nil {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionStarGiftPurchaseOffer{Accepted: action.Accepted, Declined: action.Declined,
                        Gift: tgUniqueStarGiftForViewer(action.Gift, msg.OwnerUserID), Price: tgStarGiftAmount(action.Price), ExpiresAt: action.ExpiresAt}
        case domain.MessageServiceActionStarGiftOfferDeclined:
                action := m.ServiceAction.StarGiftOfferDeclined
                if action == nil {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionStarGiftPurchaseOfferDeclined{Expired: action.Expired,
                        Gift: tgUniqueStarGiftForViewer(action.Gift, msg.OwnerUserID), Price: tgStarGiftAmount(action.Price)}
        case domain.MessageServiceActionGiftCode:
                // Раунд 56: messageActionGiftCode — гифткод Premium от розыгрыша
                // (via_giveaway) либо невостребованный приз (unclaimed).
                action := m.ServiceAction.GiftCode
                if action == nil || action.Days <= 0 || action.Slug == "" ||
                ((action.Currency == "" || action.Amount <= 0) &&
                        (action.CryptoCurrency == "" || action.CryptoAmount <= 0)) {
                        return &tg.MessageActionEmpty{}
                }
                out := &tg.MessageActionGiftCode{
                        Days: action.Days, Slug: action.Slug,
                }
                if action.ViaGiveaway {
                        out.SetViaGiveaway(true)
                }
                if action.Unclaimed {
                        out.SetUnclaimed(true)
                }
                if action.BoostPeer != (domain.Peer{}) {
                        if peer := tgPeer(action.BoostPeer); peer != nil {
                                out.SetBoostPeer(peer)
                        }
                }
                if action.Currency != "" && action.Amount > 0 {
                        out.SetCurrency(action.Currency)
                        out.SetAmount(action.Amount)
                }
                // Раунд 62: crypto-пара — полная цена приза (/premium as_prize);
                // клиент рисует её в сервисном сообщении о гифткоде.
                if action.CryptoCurrency != "" && action.CryptoAmount > 0 {
                        out.SetCryptoCurrency(action.CryptoCurrency)
                        out.SetCryptoAmount(action.CryptoAmount)
                }
                if action.Message != "" {
                        out.SetMessage(tg.TextWithEntities{Text: action.Message})
                }
                return out
        case domain.MessageServiceActionPrizeStars:
                // Раунд 56: messageActionPrizeStars — звёзды из розыгрыша
                // (unclaimed — возврат невостребованных организатору).
                prize := m.ServiceAction.PrizeStars
                if prize == nil || prize.Stars <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                prizeOut := &tg.MessageActionPrizeStars{Stars: prize.Stars}
                if prize.Unclaimed {
                        prizeOut.Unclaimed = true
                }
                if prize.TransactionID != "" && !msg.Out {
                        prizeOut.TransactionID = prize.TransactionID
                }
                // BoostPeer и GiveawayMsgID в этой схеме безусловные (без flags).
                if prize.BoostPeer != (domain.Peer{}) {
                        if peer := tgPeer(prize.BoostPeer); peer != nil {
                                prizeOut.BoostPeer = peer
                        }
                }
                if prize.GiveawayMsgID > 0 {
                        prizeOut.GiveawayMsgID = prize.GiveawayMsgID
                }
                return prizeOut
        case domain.MessageServiceActionGiveawayResults:
                // Раунд 56: messageActionGiveawayResults — итоги розыгрыша в канале.
                results := m.ServiceAction.GiveawayResults
                if results == nil || (results.WinnersCount <= 0 && results.UnclaimedCount <= 0) {
                        return &tg.MessageActionEmpty{}
                }
                resultsOut := &tg.MessageActionGiveawayResults{
                        WinnersCount: results.WinnersCount, UnclaimedCount: results.UnclaimedCount,
                }
                if results.Stars {
                        resultsOut.Stars = true
                }
                return resultsOut
        case domain.MessageServiceActionGiveawayLaunch:
                // Раунд 62: messageActionGiveawayLaunch — сервисное сообщение о старте
                // розыгрыша в главном канале/группе (Stars>0 — звёздный розыгрыш).
                launch := m.ServiceAction.GiveawayLaunch
                if launch == nil {
                        return &tg.MessageActionEmpty{}
                }
                launchOut := &tg.MessageActionGiveawayLaunch{}
                if launch.Stars > 0 {
                        launchOut.SetStars(launch.Stars)
                }
                return launchOut
        case domain.MessageServiceActionPaymentSent:
                // Раунд 56: messageActionPaymentSent — квитанция об оплате в чате
                // с обслуживающим ботом (Premium Bot).
                paid := m.ServiceAction.PaymentSent
                if paid == nil || paid.Currency == "" || paid.TotalAmount <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionPaymentSent{Currency: paid.Currency, TotalAmount: paid.TotalAmount}
        case domain.MessageServiceActionGiftPremium:
                action := m.ServiceAction.GiftPremium
                if action == nil || action.Currency == "" || action.Amount <= 0 || action.Days <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                out := &tg.MessageActionGiftPremium{
                        Currency: action.Currency,
                        Amount:   action.Amount,
                        Days:     action.Days,
                }
                // Раунд 56: crypto-пара (flags.0) — цена подписки «n TON (~ n $)»
                // в заголовке ActionGiftInbound; без неё клиент показывает только
                // фиат formatCurrency(amount, currency).
                if action.CryptoCurrency != "" && action.CryptoAmount > 0 {
                        out.SetCryptoCurrency(action.CryptoCurrency)
                        out.SetCryptoAmount(action.CryptoAmount)
                }
                if action.Message.Text != "" {
                        out.SetMessage(tg.TextWithEntities{
                                Text:     action.Message.Text,
                                Entities: tgMessageEntities(action.Message.Entities),
                        })
                }
                return out
        case domain.MessageServiceActionPaidMessagesRefunded:
                // messageActionPaidMessagesRefunded#ac1f1fcd: владелец платы вернул
                // плательщику звёзды за сообщения чата (toggleNoPaidMessagesException
                // с refund_charged=true). Официальные клиенты рисуют сервисное
                // сообщение о возврате в самом диалоге. Ветка была утрачена при
                // переписывании «server fixes 12» и восстановлена в раунде 54:
                // без неё сервисное сообщение проектируется в MessageActionEmpty.
                action := m.ServiceAction.PaidMessagesRefunded
                if action == nil || action.Stars <= 0 {
                        return &tg.MessageActionEmpty{}
                }
                return &tg.MessageActionPaidMessagesRefunded{
                        Count: action.Count,
                        Stars: action.Stars,
                }
        default:
                return &tg.MessageActionEmpty{}
        }
}

// tgMessageActionStarGiftUnique проецирует messageActionStarGiftUnique с учётом
// зрителя (viewerUserID — owner_user_id бокса сообщения): владелец не получает
// offer_min_stars своего подарка. viewerUserID<=0 (канальные проекции без
// зрителя) сохраняет прежнее поведение.
func tgMessageActionStarGiftUnique(action *domain.MessageStarGiftUniqueAction, viewerUserID int64) tg.MessageActionClass {
        if action == nil {
                return &tg.MessageActionEmpty{}
        }
        out := &tg.MessageActionStarGiftUnique{
                Upgrade: action.Upgrade, Saved: action.Saved, PrepaidUpgrade: action.PrepaidUpgrade,
                Transferred: action.Transferred, Refunded: action.Refunded, Assigned: action.Assigned,
                FromOffer: action.FromOffer, Craft: action.Craft,
                NameHidden: action.NameHidden,
                Gift:       tgUniqueStarGiftForViewer(action.Gift, viewerUserID),
        }
        // Round 58: комментарий покупателя с маркета — messageActionStarGiftUnique.
        // message (TextWithEntities) + name_hidden (flags). Публичный комментарий
        // видят все зрители чата; приватный («только для получателя») уходит с
        // name_hidden=1, и клиент скрывает его от посторонних.
        if strings.TrimSpace(action.Message) != "" {
                msg := tg.TextWithEntities{Text: action.Message}
                if ents := tgMessageEntities(action.MessageEntities); len(ents) > 0 {
                        msg.Entities = ents
                }
                out.SetMessage(msg)
        }
        if action.CanExportAt > 0 {
                out.SetCanExportAt(action.CanExportAt)
        }
        if action.TransferStars > 0 {
                out.SetTransferStars(action.TransferStars)
        }
        if action.ResaleAmount != nil {
                out.SetResaleAmount(tgStarGiftAmount(*action.ResaleAmount))
        }
        if action.CanTransferAt > 0 {
                out.SetCanTransferAt(action.CanTransferAt)
        }
        if action.CanResellAt > 0 {
                out.SetCanResellAt(action.CanResellAt)
        }
        if action.DropOriginalDetailsStars > 0 {
                out.SetDropOriginalDetailsStars(action.DropOriginalDetailsStars)
        }
        // Channel Craft is not executable yet. Gate on the authoritative gift owner
        // as a final wire boundary so historical JSON/admin-log actions or a future
        // constructor cannot accidentally expose Android's Craft entry marker.
        if action.Gift.Owner.Type == domain.PeerTypeUser && action.CanCraftAt > 0 {
                out.SetCanCraftAt(action.CanCraftAt)
        }
        if action.FromUserID != 0 {
                out.SetFromID(&tg.PeerUser{UserID: action.FromUserID})
        } else if action.FromPeer.Type == domain.PeerTypeChannel && action.FromPeer.ID != 0 {
                // Передача подарка от канала уходит от имени 777000: from_id должен
                // указывать на канал, иначе клиент подписывает сообщение
                // «Telegram передал(а)…» вместо «{канал} передал(а)…».
                out.SetFromID(&tg.PeerChannel{ChannelID: action.FromPeer.ID})
        }
        if peer := tgPeer(action.Peer); peer != nil {
                out.SetPeer(peer)
        }
        if action.SavedID != 0 {
                out.SetSavedID(action.SavedID)
        }
        return out
}

func tgPeerList(peers []domain.Peer) []tg.PeerClass {
        out := make([]tg.PeerClass, 0, len(peers))
        for _, peer := range peers {
                if converted := tgPeer(peer); converted != nil {
                        out = append(out, converted)
                }
        }
        return out
}

func tgMessagesDiscussionMessage(viewerUserID int64, in domain.ChannelDiscussionMessage) *tg.MessagesDiscussionMessage {
        messages := make([]tg.MessageClass, 0, len(in.Messages))
        for _, msg := range in.Messages {
                if item := tgChannelMessage(viewerUserID, msg); item != nil {
                        messages = append(messages, item)
                }
        }
        channels := make([]domain.Channel, 0, 2+len(in.Channels))
        if in.PostChannel.ID != 0 {
                channels = append(channels, in.PostChannel)
        }
        if in.DiscussionChannel.ID != 0 && in.DiscussionChannel.ID != in.PostChannel.ID {
                channels = append(channels, in.DiscussionChannel)
        }
        channels = append(channels, in.Channels...)
        out := &tg.MessagesDiscussionMessage{
                Messages:    messages,
                Chats:       tgChannels(viewerUserID, channels),
                Users:       tgUsers(in.Users),
                UnreadCount: in.UnreadCount,
        }
        if in.MaxID > 0 {
                out.SetMaxID(in.MaxID)
        }
        if in.ReadInboxMaxID > 0 {
                out.SetReadInboxMaxID(in.ReadInboxMaxID)
        }
        if in.ReadOutboxMaxID > 0 {
                out.SetReadOutboxMaxID(in.ReadOutboxMaxID)
        }
        return out
}

func tgMessageReplyHeader(m domain.Message) tg.MessageReplyHeaderClass {
        if m.ReplyTo == nil {
                return nil
        }
        // story 回复（评论）投影为独立的 messageReplyStoryHeader（peer=story 作者 + story_id）。
        if m.ReplyTo.StoryID > 0 {
                peer := tgPeer(m.ReplyTo.Peer)
                if peer == nil {
                        return nil
                }
                return &tg.MessageReplyStoryHeader{Peer: peer, StoryID: m.ReplyTo.StoryID}
        }
        if m.ReplyTo.MessageID <= 0 && m.ReplyTo.TopMessageID <= 0 {
                return nil
        }
        header := &tg.MessageReplyHeader{}
        if m.ReplyTo.ForumTopic {
                header.SetForumTopic(true)
        }
        if m.ReplyTo.MessageID > 0 {
                header.SetReplyToMsgID(m.ReplyTo.MessageID)
        }
        if m.ReplyTo.TopMessageID > 0 {
                header.SetReplyToTopID(m.ReplyTo.TopMessageID)
        }
        if m.ReplyTo.Peer.ID != 0 && m.ReplyTo.Peer != m.Peer {
                if peer := tgPeer(m.ReplyTo.Peer); peer != nil {
                        header.SetReplyToPeerID(peer)
                }
        }
        if m.ReplyTo.QuoteText != "" {
                header.SetQuote(true)
                header.SetQuoteText(m.ReplyTo.QuoteText)
                header.SetQuoteEntities(tgMessageEntities(m.ReplyTo.QuoteEntities))
                header.SetQuoteOffset(m.ReplyTo.QuoteOffset)
        }
        return header
}

func tgMessageFwdHeader(fwd *domain.MessageForward) *tg.MessageFwdHeader {
        if fwd == nil || (fwd.Date == 0 && fwd.From.ID == 0 && fwd.FromName == "" && fwd.ChannelPost == 0 && fwd.SavedFrom.ID == 0 && fwd.SavedFromMsgID == 0) {
                return nil
        }
        header := &tg.MessageFwdHeader{Date: fwd.Date}
        if peer := tgPeer(fwd.From); peer != nil {
                header.SetFromID(peer)
        }
        if fwd.FromName != "" {
                header.SetFromName(fwd.FromName)
        }
        if fwd.ChannelPost > 0 {
                header.SetChannelPost(fwd.ChannelPost)
        }
        if peer := tgPeer(fwd.SavedFrom); peer != nil {
                header.SetSavedFromPeer(peer)
        }
        if fwd.SavedFromMsgID > 0 {
                header.SetSavedFromMsgID(fwd.SavedFromMsgID)
        }
        return header
}

func tgMessageReactions(viewerUserID int64, in *domain.ChannelMessageReactions) *tg.MessageReactions {
        if in == nil {
                return nil
        }
        out := &tg.MessageReactions{
                Results: make([]tg.ReactionCount, 0, len(in.Results)),
        }
        if in.CanSeeList {
                out.SetCanSeeList(true)
        }
        if in.AsTags {
                out.SetReactionsAsTags(true)
        }
        for _, item := range in.Results {
                reaction := tgMessageReaction(item.Reaction)
                if reaction == nil || item.Count <= 0 {
                        continue
                }
                count := tg.ReactionCount{
                        Reaction: reaction,
                        Count:    item.Count,
                }
                if item.ChosenOrder > 0 {
                        count.SetChosenOrder(item.ChosenOrder)
                }
                out.Results = append(out.Results, count)
        }
        if len(in.Recent) > 0 {
                recent := make([]tg.MessagePeerReaction, 0, len(in.Recent))
                for _, item := range in.Recent {
                        if converted := tgMessagePeerReaction(viewerUserID, item); converted != nil {
                                recent = append(recent, *converted)
                        }
                }
                if len(recent) > 0 {
                        out.SetRecentReactions(recent)
                }
        }
        // 付费 reaction：注入 ReactionPaid 计数 + top reactors（My/chosen 由 in.Paid 的视角数据驱动，
        // 调用方对他人视角已抹除 My/MyStars）。统一在此注入，覆盖所有频道消息读路径。
        if in.Paid != nil {
                injectPaidReaction(out, *in.Paid)
        }
        if out.Results == nil {
                out.Results = []tg.ReactionCount{}
        }
        return out
}

func tgMessagePeerReaction(viewerUserID int64, in domain.ChannelMessagePeerReaction) *tg.MessagePeerReaction {
        reaction := tgMessageReaction(in.Reaction)
        if reaction == nil || in.UserID == 0 {
                return nil
        }
        out := &tg.MessagePeerReaction{
                PeerID:   &tg.PeerUser{UserID: in.UserID},
                Date:     in.Date,
                Reaction: reaction,
        }
        if in.Big {
                out.SetBig(true)
        }
        if in.Unread && in.SenderUserID == viewerUserID {
                out.SetUnread(true)
        }
        if in.My || in.UserID == viewerUserID {
                out.SetMy(true)
        }
        return out
}

func tgMessageReaction(in domain.MessageReaction) tg.ReactionClass {
        switch in.Type {
        case domain.MessageReactionEmoji:
                if in.Emoticon == "" {
                        return nil
                }
                return &tg.ReactionEmoji{Emoticon: in.Emoticon}
        case domain.MessageReactionCustomEmoji:
                if in.DocumentID <= 0 {
                        return nil
                }
                return &tg.ReactionCustomEmoji{DocumentID: in.DocumentID}
        default:
                return nil
        }
}

func tgMessageEntities(entities []domain.MessageEntity) []tg.MessageEntityClass {
        if len(entities) == 0 {
                return nil
        }
        out := make([]tg.MessageEntityClass, 0, len(entities))
        for _, entity := range entities {
                switch entity.Type {
                case domain.MessageEntityBold:
                        out = append(out, &tg.MessageEntityBold{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityItalic:
                        out = append(out, &tg.MessageEntityItalic{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityUnderline:
                        out = append(out, &tg.MessageEntityUnderline{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityStrike:
                        out = append(out, &tg.MessageEntityStrike{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityCode:
                        out = append(out, &tg.MessageEntityCode{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityPre:
                        out = append(out, &tg.MessageEntityPre{Offset: entity.Offset, Length: entity.Length, Language: entity.Language})
                case domain.MessageEntityTextURL:
                        out = append(out, &tg.MessageEntityTextURL{Offset: entity.Offset, Length: entity.Length, URL: entity.URL})
                case domain.MessageEntityMentionName:
                        out = append(out, &tg.MessageEntityMentionName{Offset: entity.Offset, Length: entity.Length, UserID: entity.UserID})
                case domain.MessageEntitySpoiler:
                        out = append(out, &tg.MessageEntitySpoiler{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityBlockquote:
                        out = append(out, &tg.MessageEntityBlockquote{Offset: entity.Offset, Length: entity.Length, Collapsed: entity.Collapsed})
                case domain.MessageEntityCustomEmoji:
                        out = append(out, &tg.MessageEntityCustomEmoji{Offset: entity.Offset, Length: entity.Length, DocumentID: entity.DocumentID})
                case domain.MessageEntityMention:
                        out = append(out, &tg.MessageEntityMention{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityHashtag:
                        out = append(out, &tg.MessageEntityHashtag{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityCashtag:
                        out = append(out, &tg.MessageEntityCashtag{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityBotCommand:
                        out = append(out, &tg.MessageEntityBotCommand{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityURL:
                        out = append(out, &tg.MessageEntityURL{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityEmail:
                        out = append(out, &tg.MessageEntityEmail{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityPhone:
                        out = append(out, &tg.MessageEntityPhone{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityBankCard:
                        out = append(out, &tg.MessageEntityBankCard{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityFormattedDate:
                        out = append(out, &tg.MessageEntityFormattedDate{
                                Offset:    entity.Offset,
                                Length:    entity.Length,
                                Date:      entity.Date,
                                Relative:  entity.Relative,
                                ShortTime: entity.ShortTime,
                                LongTime:  entity.LongTime,
                                ShortDate: entity.ShortDate,
                                LongDate:  entity.LongDate,
                                DayOfWeek: entity.DayOfWeek,
                        })
                case domain.MessageEntityDiffInsert:
                        out = append(out, &tg.MessageEntityDiffInsert{Offset: entity.Offset, Length: entity.Length})
                case domain.MessageEntityDiffReplace:
                        out = append(out, &tg.MessageEntityDiffReplace{Offset: entity.Offset, Length: entity.Length, OldText: entity.OldText})
                case domain.MessageEntityDiffDelete:
                        out = append(out, &tg.MessageEntityDiffDelete{Offset: entity.Offset, Length: entity.Length})
                }
        }
        return out
}

func domainMessageEntities(entities []tg.MessageEntityClass) []domain.MessageEntity {
        return domainMessageEntitiesForViewer(0, entities)
}

// domainMessageEntitiesForViewer 把客户端实体转成 domain 形态并原样保留语义
// 字段；inputMessageEntityMentionName 携带 InputUser，inputUserSelf 解析为
// viewerUserID（viewer 未知时该实体丢弃而不是落成 user_id=0）。
func domainMessageEntitiesForViewer(viewerUserID int64, entities []tg.MessageEntityClass) []domain.MessageEntity {
        if len(entities) == 0 {
                return nil
        }
        out := make([]domain.MessageEntity, 0, len(entities))
        for _, entity := range entities {
                switch e := entity.(type) {
                case *tg.MessageEntityBold:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityBold, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityItalic:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityItalic, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityUnderline:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityUnderline, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityStrike:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityStrike, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityCode:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityCode, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityPre:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityPre, Offset: e.Offset, Length: e.Length, Language: e.Language})
                case *tg.MessageEntityTextURL:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityTextURL, Offset: e.Offset, Length: e.Length, URL: e.URL})
                case *tg.MessageEntityMentionName:
                        if e.UserID != 0 {
                                out = append(out, domain.MessageEntity{Type: domain.MessageEntityMentionName, Offset: e.Offset, Length: e.Length, UserID: e.UserID})
                        }
                case *tg.InputMessageEntityMentionName:
                        userID := int64(0)
                        switch input := e.UserID.(type) {
                        case *tg.InputUser:
                                userID = input.UserID
                        case *tg.InputUserSelf:
                                userID = viewerUserID
                        }
                        if userID != 0 {
                                out = append(out, domain.MessageEntity{Type: domain.MessageEntityMentionName, Offset: e.Offset, Length: e.Length, UserID: userID})
                        }
                case *tg.MessageEntitySpoiler:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntitySpoiler, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityBlockquote:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityBlockquote, Offset: e.Offset, Length: e.Length, Collapsed: e.Collapsed})
                case *tg.MessageEntityCustomEmoji:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityCustomEmoji, Offset: e.Offset, Length: e.Length, DocumentID: e.DocumentID})
                case *tg.MessageEntityMention:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityMention, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityHashtag:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityHashtag, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityCashtag:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityCashtag, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityBotCommand:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityBotCommand, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityURL:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityURL, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityEmail:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityEmail, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityPhone:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityPhone, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityBankCard:
                        out = append(out, domain.MessageEntity{Type: domain.MessageEntityBankCard, Offset: e.Offset, Length: e.Length})
                case *tg.MessageEntityFormattedDate:
                        out = append(out, domain.MessageEntity{
                                Type:      domain.MessageEntityFormattedDate,
                                Offset:    e.Offset,
                                Length:    e.Length,
                                Date:      e.Date,
                                Relative:  e.Relative || e.GetRelative(),
                                ShortTime: e.ShortTime || e.GetShortTime(),
                                LongTime:  e.LongTime || e.GetLongTime(),
                                ShortDate: e.ShortDate || e.GetShortDate(),
                                LongDate:  e.LongDate || e.GetLongDate(),
                                DayOfWeek: e.DayOfWeek || e.GetDayOfWeek(),
                        })
                }
        }
        return out
}

func tgPeer(p domain.Peer) tg.PeerClass {
        switch p.Type {
        case domain.PeerTypeUser:
                return &tg.PeerUser{UserID: p.ID}
        case domain.PeerTypeChannel:
                return &tg.PeerChannel{ChannelID: p.ID}
        default:
                return nil
        }
}

func tgMigratedLegacyChat(viewerUserID int64, ch domain.Channel, self *domain.ChannelMember) *tg.Chat {
        if ch.ID == 0 || ch.Deleted {
                return nil
        }
        out := &tg.Chat{
                Creator:           ch.CreatorUserID == viewerUserID && viewerUserID != 0,
                Deactivated:       true,
                Noforwards:        ch.NoForwards,
                ID:                ch.ID,
                Title:             ch.Title,
                Photo:             tgChatPhoto(ch),
                ParticipantsCount: ch.ParticipantsCount,
                Date:              ch.Date,
                Version:           ch.Pts,
        }
        out.SetMigratedTo(&tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash})
        if self != nil {
                if self.Status == domain.ChannelMemberLeft {
                        out.Left = true
                }
                switch self.Role {
                case domain.ChannelRoleCreator:
                        out.Creator = true
                        out.SetAdminRights(tgChatAdminRights(self.AdminRights))
                case domain.ChannelRoleAdmin:
                        out.SetAdminRights(tgChatAdminRights(self.AdminRights))
                }
        }
        out.SetDefaultBannedRights(tgDefaultChatBannedRights(ch.DefaultBannedRights))
        return out
}
