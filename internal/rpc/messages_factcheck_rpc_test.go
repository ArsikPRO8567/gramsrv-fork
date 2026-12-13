package rpc

import (
        "context"
        "strings"
        "testing"

        "github.com/iamxvbaba/td/clock"
        "github.com/iamxvbaba/td/tg"
        "go.uber.org/zap/zaptest"

        appchannels "telesrv/internal/app/channels"
        appusers "telesrv/internal/app/users"
        "telesrv/internal/domain"
        "telesrv/internal/store/memory"
)

// Раунд 64: факт-чеки постов каналов (factCheck#b89bfccf). Право управления —
// users.factchecker (ботам — плюс service_account); чтение — всем зрителям.

func newFactCheckFixture(t *testing.T) (*rpcChannelFixture, *memory.UserStore, *appusers.Service) {
        t.Helper()
        userStore := memory.NewUserStore()
        channelStore := memory.NewChannelStore()
        usersService := appusers.NewService(userStore)
        f := &rpcChannelFixture{
                t:        t,
                ctx:      context.Background(),
                users:    userStore,
                channels: channelStore,
                router: New(Config{}, Deps{
                        Users:       usersService,
                        Factchecker: usersService,
                        Channels:    appchannels.NewService(channelStore),
                }, zaptest.NewLogger(t), clock.System),
        }
        return f, userStore, usersService
}

func sendFactCheckPost(t *testing.T, f *rpcChannelFixture, owner domain.User, channel *tg.Channel, text string, randomID int64) int {
        t.Helper()
        sent, err := f.router.onMessagesSendMessage(f.userCtx(owner), &tg.MessagesSendMessageRequest{
                Peer:     inputPeerChannel(channel),
                Message:  text,
                RandomID: randomID,
        })
        if err != nil {
                t.Fatalf("send channel post: %v", err)
        }
        return sent.(*tg.Updates).Updates[1].(*tg.UpdateNewChannelMessage).Message.(*tg.Message).ID
}

func TestFactCheckEditRequiresFactcheckerFlag(t *testing.T) {
        f, _, _ := newFactCheckFixture(t)
        r := f.router
        owner := f.user(9111, "15550009111", "Owner")
        channel := f.createLegacyMegagroup(owner, "Fact Check Channel")
        ownerCtx := f.userCtx(owner)
        msgID := sendFactCheckPost(t, f, owner, channel, "post without factcheck", 9111001)

        // Без флага factchecker — 403 FACTCHECK_EDIT_FORBIDDEN.
        _, err := r.onMessagesEditFactCheck(ownerCtx, &tg.MessagesEditFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: msgID,
                Text:  tg.TextWithEntities{Text: "подтверждено"},
        })
        if err == nil || !strings.Contains(err.Error(), "FACTCHECK_EDIT_FORBIDDEN") {
                t.Fatalf("edit without flag err = %v, want FACTCHECK_EDIT_FORBIDDEN", err)
        }
        // Чтение доступно всем: пост без факт-чека отвечает пустым factCheck.
        got, err := r.onMessagesGetFactCheck(ownerCtx, &tg.MessagesGetFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: []int{msgID},
        })
        if err != nil {
                t.Fatalf("get factcheck without flag: %v", err)
        }
        if len(got) != 1 || got[0].Text.Text != "" {
                t.Fatalf("empty factcheck = %+v, want one empty entry", got)
        }
}

func TestFactCheckEditGetDeleteFlow(t *testing.T) {
        f, _, usersService := newFactCheckFixture(t)
        r := f.router
        owner := f.user(9112, "15550009112", "Owner")
        viewer := f.user(9113, "15550009113", "Viewer")
        channel := f.createLegacyMegagroup(owner, "Fact Check Flow", viewer)
        ownerCtx := f.userCtx(owner)
        viewerCtx := f.userCtx(viewer)
        msgID := sendFactCheckPost(t, f, owner, channel, "post to fact-check", 9112001)

        // Выдаём флаг фактчекера — правка начинает работать.
        if err := usersService.SetFactchecker(context.Background(), owner.ID, true); err != nil {
                t.Fatalf("set factchecker flag: %v", err)
        }
        edited, err := r.onMessagesEditFactCheck(ownerCtx, &tg.MessagesEditFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: msgID,
                Text:  tg.TextWithEntities{Text: "Информация подтверждена"},
        })
        if err != nil {
                t.Fatalf("edit factcheck: %v", err)
        }
        // Echo автора: updateEditChannelMessage с factcheck.
        var echoFact *tg.FactCheck
        for _, upd := range edited.(*tg.Updates).Updates {
                if edit, ok := upd.(*tg.UpdateEditChannelMessage); ok {
                        fc, hasFact := edit.Message.(*tg.Message).GetFactcheck()
                        if !hasFact {
                                t.Fatalf("echo updateEditChannelMessage without factcheck")
                        }
                        echoFact = &fc
                }
        }
        if echoFact == nil {
                t.Fatalf("echo updates missing updateEditChannelMessage")
        }
        if echoFact.Text.Text != "Информация подтверждена" {
                t.Fatalf("echo factcheck text = %q", echoFact.Text.Text)
        }
        if echoFact.Hash == 0 {
                t.Fatalf("echo factcheck hash = 0, want content hash")
        }

        // Зритель читает факт-чек и через getFactCheck, и через проекцию сообщения.
        got, err := r.onMessagesGetFactCheck(viewerCtx, &tg.MessagesGetFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: []int{msgID},
        })
        if err != nil {
                t.Fatalf("viewer get factcheck: %v", err)
        }
        if len(got) != 1 || got[0].Text.Text != "Информация подтверждена" {
                t.Fatalf("viewer factcheck = %+v", got)
        }
        history, err := r.deps.Channels.GetMessages(viewerCtx, viewer.ID, channel.ID, []int{msgID})
        if err != nil {
                t.Fatalf("get channel messages: %v", err)
        }
        if len(history.Messages) != 1 || history.Messages[0].FactCheck == nil || history.Messages[0].FactCheck.Text != "Информация подтверждена" {
                t.Fatalf("message projection missing factcheck: %+v", history.Messages[0].FactCheck)
        }

        // Правка текста обновляет factcheck.
        if _, err := r.onMessagesEditFactCheck(ownerCtx, &tg.MessagesEditFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: msgID,
                Text:  tg.TextWithEntities{Text: "Информация опровергнута"},
        }); err != nil {
                t.Fatalf("re-edit factcheck: %v", err)
        }
        got, err = r.onMessagesGetFactCheck(viewerCtx, &tg.MessagesGetFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: []int{msgID},
        })
        if err != nil {
                t.Fatalf("viewer get factcheck after re-edit: %v", err)
        }
        if got[0].Text.Text != "Информация опровергнута" {
                t.Fatalf("factcheck after re-edit = %q", got[0].Text.Text)
        }

        // Снятие факт-чека (deleteFactCheck) — факт-чек исчезает из чтения и проекции.
        deleted, err := r.onMessagesDeleteFactCheck(ownerCtx, &tg.MessagesDeleteFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: msgID,
        })
        if err != nil {
                t.Fatalf("delete factcheck: %v", err)
        }
        if len(deleted.(*tg.Updates).Updates) == 0 {
                t.Fatalf("delete factcheck updates empty")
        }
        got, err = r.onMessagesGetFactCheck(viewerCtx, &tg.MessagesGetFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: []int{msgID},
        })
        if err != nil {
                t.Fatalf("viewer get factcheck after delete: %v", err)
        }
        if got[0].Text.Text != "" {
                t.Fatalf("factcheck after delete = %+v, want empty", got[0])
        }
        history, err = r.deps.Channels.GetMessages(viewerCtx, viewer.ID, channel.ID, []int{msgID})
        if err != nil {
                t.Fatalf("get channel messages after delete: %v", err)
        }
        if history.Messages[0].FactCheck != nil {
                t.Fatalf("message projection factcheck after delete = %+v, want nil", history.Messages[0].FactCheck)
        }

        // Повторное снятие — идемпотентный no-op с пустыми Updates.
        idempotent, err := r.onMessagesDeleteFactCheck(ownerCtx, &tg.MessagesDeleteFactCheckRequest{
                Peer:  inputPeerChannel(channel),
                MsgID: msgID,
        })
        if err != nil {
                t.Fatalf("idempotent delete factcheck: %v", err)
        }
        if len(idempotent.(*tg.Updates).Updates) != 0 {
                t.Fatalf("idempotent delete updates = %d, want 0", len(idempotent.(*tg.Updates).Updates))
        }
}

func TestFactCheckBotRequiresServiceAccount(t *testing.T) {
        f, userStore, usersService := newFactCheckFixture(t)
        r := f.router
        owner := f.user(9114, "15550009114", "Owner")

        bot, err := userStore.Create(context.Background(), domain.User{
                AccessHash: 9117, Phone: "15550009117", FirstName: "FactCheckerBot", Bot: true, BotInfoVersion: 1,
        })
        if err != nil {
                t.Fatalf("create bot: %v", err)
        }
        // Фактчекер управляет факт-чеками в каналах, к которым у него есть доступ
        // (membership-проверка пира — как у обычного редактирования сообщений).
        channelBot := f.createLegacyMegagroup(owner, "Fact Check Bots BotMember", bot)
        msgIDBot := sendFactCheckPost(t, f, owner, channelBot, "bot fact-check target bot channel", 9114003)
        botCtx := WithUserID(context.Background(), bot.ID)
        // Даже с флагом factchecker обычный бот не может управлять факт-чеками.
        if err := usersService.SetFactchecker(context.Background(), bot.ID, true); err != nil {
                t.Fatalf("set bot factchecker flag: %v", err)
        }
        _, err = r.onMessagesEditFactCheck(botCtx, &tg.MessagesEditFactCheckRequest{
                Peer:  inputPeerChannel(channelBot),
                MsgID: msgIDBot,
                Text:  tg.TextWithEntities{Text: "бот без service_account"},
        })
        if err == nil || !strings.Contains(err.Error(), "FACTCHECK_EDIT_FORBIDDEN") {
                t.Fatalf("bot edit without service_account err = %v, want FACTCHECK_EDIT_FORBIDDEN", err)
        }
        // Флаг service_account открывает управление.
        if err := usersService.SetServiceAccount(context.Background(), bot.ID, true); err != nil {
                t.Fatalf("set bot service_account: %v", err)
        }
        if _, err := r.onMessagesEditFactCheck(botCtx, &tg.MessagesEditFactCheckRequest{
                Peer:  inputPeerChannel(channelBot),
                MsgID: msgIDBot,
                Text:  tg.TextWithEntities{Text: "бот с service_account"},
        }); err != nil {
                t.Fatalf("bot edit with service_account: %v", err)
        }
        got, err := r.onMessagesGetFactCheck(botCtx, &tg.MessagesGetFactCheckRequest{
                Peer:  inputPeerChannel(channelBot),
                MsgID: []int{msgIDBot},
        })
        if err != nil {
                t.Fatalf("bot get factcheck: %v", err)
        }
        if got[0].Text.Text != "бот с service_account" {
                t.Fatalf("bot factcheck text = %q", got[0].Text.Text)
        }
}

func TestFactCheckUserPeerRejected(t *testing.T) {
        f, _, usersService := newFactCheckFixture(t)
        r := f.router
        owner := f.user(9115, "15550009115", "Owner")
        other := f.user(9116, "15550009116", "Other")
        if err := usersService.SetFactchecker(context.Background(), owner.ID, true); err != nil {
                t.Fatalf("set factchecker flag: %v", err)
        }
        // Факт-чеки существуют только на постах каналов: user-пир — MESSAGE_ID_INVALID.
        _, err := r.onMessagesEditFactCheck(f.userCtx(owner), &tg.MessagesEditFactCheckRequest{
                Peer:  &tg.InputPeerUser{UserID: other.ID, AccessHash: other.AccessHash},
                MsgID: 1,
                Text:  tg.TextWithEntities{Text: "не канал"},
        })
        if err == nil || !strings.Contains(err.Error(), "MESSAGE_ID_INVALID") {
                t.Fatalf("user peer err = %v, want MESSAGE_ID_INVALID", err)
        }
}
