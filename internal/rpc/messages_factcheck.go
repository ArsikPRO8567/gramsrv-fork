package rpc

import (
        "context"
        "strings"

        "github.com/iamxvbaba/td/tg"
        "github.com/iamxvbaba/td/tgerr"

        "telesrv/internal/domain"
)

// Раунд 64: факт-чеки постов каналов (factCheck#b89bfccf).
// Документация: https://corefork.telegram.org/methods#working-with-fact-checks,
// https://corefork.telegram.org/api/factcheck.
//
// Управление (messages.editFactCheck / messages.deleteFactCheck) доступно
// только фактчекерам: users.factchecker = true, ботам — плюс
// service_account (users.CanEditFactChecks; appConfig.can_edit_factcheck
// гейтит клиентский UI). Чтение (messages.getFactCheck и проекция
// message.factcheck в tgChannelMessage) — всем зрителям независимо от статуса.

func factCheckEditForbiddenErr() error { return tgerr.New(403, "FACTCHECK_EDIT_FORBIDDEN") }

// factCheckPermission проверяет право управления факт-чеками у автора
// запроса. deps.Factchecker == nil трактуется «право не выдано никому»
// (изолированные тестовые роутеры без зависимости).
func (r *Router) factCheckPermission(ctx context.Context, userID int64) error {
        if r.deps.Factchecker == nil {
                return factCheckEditForbiddenErr()
        }
        allowed, err := r.deps.Factchecker.CanEditFactChecks(ctx, userID)
        if err != nil {
                return internalErr()
        }
        if !allowed {
                return factCheckEditForbiddenErr()
        }
        return nil
}

// factCheckChannelPeer резолвит пира запроса. Факт-чеки существуют только
// на постах каналов: peer обязан быть каналом/супергруппой.
func (r *Router) factCheckChannelPeer(ctx context.Context, userID int64, peer tg.InputPeerClass) (domain.Peer, error) {
        out, err := r.checkedDomainPeerFromInputPeer(ctx, userID, peer)
        if err != nil {
                return domain.Peer{}, err
        }
        if out.Type != domain.PeerTypeChannel || out.ID == 0 {
                return domain.Peer{}, tgerr.New(400, "MESSAGE_ID_INVALID")
        }
        return out, nil
}

// tgFactCheck проецирует серверный факт-чек в TL factCheck#b89bfccf.
// Сервер всегда отдаёт полный текст: need_check (flags.0) не выставляется,
// country/text (flags.1) заполняются при непустом содержимом (SetFlags
// пересчитывает флаги при кодировании); hash — content-hash для
// клиентского кэша.
func tgFactCheck(fc *domain.MessageFactCheck) tg.FactCheck {
        if fc == nil {
                return tg.FactCheck{}
        }
        out := tg.FactCheck{Hash: fc.Hash}
        if fc.Country != "" {
                out.Country = fc.Country
        }
        if fc.Text != "" {
                text := tg.TextWithEntities{Text: fc.Text}
                if ents := tgMessageEntities(fc.Entities); len(ents) > 0 {
                        text.Entities = ents
                }
                out.Text = text
        }
        return out
}

// onMessagesEditFactCheck создаёт/правит факт-чек поста канала
// (messages.editFactCheck#589ee75 peer:InputPeer msg_id:int text:TextWithEntities
// = Updates). Право — только фактчекеры. Возвращает Updates с
// updateEditChannelMessage (обновлённое сообщение с factcheck) для автора
// запроса; подписчикам событие рассылает fan-out.
func (r *Router) onMessagesEditFactCheck(ctx context.Context, req *tg.MessagesEditFactCheckRequest) (tg.UpdatesClass, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if userID == 0 {
                return nil, peerIDInvalidErr()
        }
        if r.deps.Channels == nil {
                return nil, internalErr()
        }
        if err := r.factCheckPermission(ctx, userID); err != nil {
                return nil, err
        }
        peer, err := r.factCheckChannelPeer(ctx, userID, req.Peer)
        if err != nil {
                return nil, err
        }
        text := strings.TrimSpace(req.Text.Text)
        if text == "" {
                // Официальный editFactCheck не принимает пустой текст — снятие
                // выполняет messages.deleteFactCheck.
                return nil, tgerr.New(400, "MESSAGE_EMPTY")
        }
        if err := domain.ValidateFactCheckText(text); err != nil {
                return nil, tgerr.New(400, "FACTCHECK_TEXT_TOO_LONG")
        }
        res, err := r.deps.Channels.SetChannelFactCheck(ctx, userID, domain.SetChannelFactCheckRequest{
                UserID:    userID,
                ChannelID: peer.ID,
                MsgID:     req.MsgID,
                Text:      text,
                Entities:  domainMessageEntitiesForViewer(userID, req.Text.Entities),
                Date:      int(r.clock.Now().Unix()),
        })
        if err != nil {
                return nil, channelEditErr(err)
        }
        // Echo автора запроса + асинхронный fan-out подписчикам — тот же
        // механизм, что у обычного редактирования сообщений канала.
        updates := r.channelEditMessageUpdates(ctx, userID, res)
        r.enqueueChannelEditMessageFanout(ctx, userID, res)
        if updates == nil {
                updates = &tg.Updates{}
        }
        return updates, nil
}

// onMessagesDeleteFactCheck снимает факт-чек поста канала
// (messages.deleteFactCheck#d1da940c peer:InputPeer msg_id:int = Updates).
// Право — только фактчекеры. Отсутствие факт-чека — идемпотентный no-op
// с пустыми Updates.
func (r *Router) onMessagesDeleteFactCheck(ctx context.Context, req *tg.MessagesDeleteFactCheckRequest) (tg.UpdatesClass, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if userID == 0 {
                return nil, peerIDInvalidErr()
        }
        if r.deps.Channels == nil {
                return nil, internalErr()
        }
        if err := r.factCheckPermission(ctx, userID); err != nil {
                return nil, err
        }
        peer, err := r.factCheckChannelPeer(ctx, userID, req.Peer)
        if err != nil {
                return nil, err
        }
        res, err := r.deps.Channels.SetChannelFactCheck(ctx, userID, domain.SetChannelFactCheckRequest{
                UserID:    userID,
                ChannelID: peer.ID,
                MsgID:     req.MsgID,
                Text:      "",
                Date:      int(r.clock.Now().Unix()),
        })
        if err != nil {
                return nil, channelEditErr(err)
        }
        if res.Event.Pts == 0 {
                // Снимать было нечего — идемпотентный ответ без событий.
                return &tg.Updates{}, nil
        }
        updates := r.channelEditMessageUpdates(ctx, userID, res)
        r.enqueueChannelEditMessageFanout(ctx, userID, res)
        if updates == nil {
                updates = &tg.Updates{}
        }
        return updates, nil
}

// onMessagesGetFactCheck возвращает факт-чеки запрошенных постов канала
// (messages.getFactCheck#b9cdc5ee peer:InputPeer msg_id:Vector<int>
// = Vector<FactCheck>). Доступно всем пользователям; посты без факт-чека
// отвечают пустым factCheck (hash=0, флаги не выставлены).
func (r *Router) onMessagesGetFactCheck(ctx context.Context, req *tg.MessagesGetFactCheckRequest) ([]tg.FactCheck, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if userID == 0 {
                return nil, peerIDInvalidErr()
        }
        if r.deps.Channels == nil {
                return nil, internalErr()
        }
        peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
        if err != nil {
                return nil, err
        }
        if peer.Type != domain.PeerTypeChannel || peer.ID == 0 {
                out := make([]tg.FactCheck, 0, len(req.MsgID))
                for range req.MsgID {
                        out = append(out, tg.FactCheck{})
                }
                return out, nil
        }
        ids := make([]int, 0, len(req.MsgID))
        for _, id := range req.MsgID {
                if id > 0 && id <= domain.MaxMessageBoxID {
                        ids = append(ids, id)
                } else {
                        ids = append(ids, 0)
                }
        }
        checks, err := r.deps.Channels.GetChannelFactChecks(ctx, peer.ID, ids)
        if err != nil {
                return nil, internalErr()
        }
        out := make([]tg.FactCheck, 0, len(ids))
        for _, id := range ids {
                out = append(out, tgFactCheck(checks[id]))
        }
        return out, nil
}
