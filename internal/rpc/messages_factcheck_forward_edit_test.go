package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/store/memory"
)

// Раунд 65: логика факт-чеков на постах каналов при редактировании и
// пересылке. Правила:
//   - редактирование поста админом сохраняет факт-чек;
//   - пересылка поста С автором (forward-заголовок сохраняется) переносит
//     факт-чек на копию;
//   - пересылка БЕЗ автора (от своего имени, с возможностью редактировать —
//     drop_author) факт-чек не переносит (слетает).

func newFactCheckForwardFixture(t *testing.T) (*rpcChannelFixture, *appusers.Service) {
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
	return f, usersService
}

// factCheckOf достаёт factCheck из проекции UpdateNewChannelMessage.
func factCheckOf(t *testing.T, updates tg.UpdatesClass) *tg.FactCheck {
	t.Helper()
	tgUpdates, ok := updates.(*tg.Updates)
	if !ok {
		t.Fatalf("updates type %T, want *tg.Updates", updates)
	}
	for _, upd := range tgUpdates.Updates {
		if newMsg, ok := upd.(*tg.UpdateNewChannelMessage); ok {
			if msg, ok := newMsg.Message.(*tg.Message); ok {
				if fc, has := msg.GetFactcheck(); has {
					return &fc
				}
				return nil
			}
		}
	}
	t.Fatalf("updates missing UpdateNewChannelMessage")
	return nil
}

func TestFactCheckSurvivesPostEdit(t *testing.T) {
	f, usersService := newFactCheckForwardFixture(t)
	r := f.router
	owner := f.user(9121, "15550009121", "Owner")
	channel := f.createLegacyMegagroup(owner, "Fact Check Edit Keep")
	ownerCtx := f.userCtx(owner)
	msgID := sendFactCheckPost(t, f, owner, channel, "edited post target", 9121001)

	if err := usersService.SetFactchecker(context.Background(), owner.ID, true); err != nil {
		t.Fatalf("set factchecker flag: %v", err)
	}
	if _, err := r.onMessagesEditFactCheck(ownerCtx, &tg.MessagesEditFactCheckRequest{
		Peer:  inputPeerChannel(channel),
		MsgID: msgID,
		Text:  tg.TextWithEntities{Text: "подтверждено фактчекером"},
	}); err != nil {
		t.Fatalf("set factcheck: %v", err)
	}

	// Редактирование текста поста админом — факт-чек сохраняется.
	editReq := &tg.MessagesEditMessageRequest{
		Peer: inputPeerChannel(channel),
		ID:   msgID,
	}
	editReq.SetMessage("отредактированный текст поста")
	if _, err := r.onMessagesEditMessage(ownerCtx, editReq); err != nil {
		t.Fatalf("edit channel post: %v", err)
	}
	got, err := r.onMessagesGetFactCheck(ownerCtx, &tg.MessagesGetFactCheckRequest{
		Peer:  inputPeerChannel(channel),
		MsgID: []int{msgID},
	})
	if err != nil {
		t.Fatalf("get factcheck after post edit: %v", err)
	}
	if len(got) != 1 || got[0].Text.Text != "подтверждено фактчекером" {
		t.Fatalf("factcheck after post edit = %+v, want preserved", got)
	}
	// Проекция отредактированного сообщения несёт факт-чек.
	history, err := r.deps.Channels.GetMessages(ownerCtx, owner.ID, channel.ID, []int{msgID})
	if err != nil {
		t.Fatalf("get channel messages after edit: %v", err)
	}
	if len(history.Messages) != 1 || history.Messages[0].FactCheck == nil || history.Messages[0].FactCheck.Text != "подтверждено фактчекером" {
		t.Fatalf("edited message projection missing factcheck: %+v", history.Messages[0].FactCheck)
	}
}

func TestFactCheckForwardWithAndWithoutAuthor(t *testing.T) {
	f, usersService := newFactCheckForwardFixture(t)
	r := f.router
	owner := f.user(9122, "15550009122", "Owner")
	viewer := f.user(9123, "15550009123", "Viewer")
	source := f.createLegacyMegagroup(owner, "Fact Check Forward Source")
	dest := f.createLegacyMegagroup(owner, "Fact Check Forward Dest", viewer)
	if err := usersService.SetFactchecker(context.Background(), owner.ID, true); err != nil {
		t.Fatalf("set factchecker flag: %v", err)
	}
	ownerCtx := f.userCtx(owner)
	msgID := sendFactCheckPost(t, f, owner, source, "пересылаемый пост", 9122001)
	if _, err := r.onMessagesEditFactCheck(ownerCtx, &tg.MessagesEditFactCheckRequest{
		Peer:  inputPeerChannel(source),
		MsgID: msgID,
		Text:  tg.TextWithEntities{Text: "факт-чек пересылки"},
	}); err != nil {
		t.Fatalf("set factcheck: %v", err)
	}

	// Пересылка С автором — факт-чек переносится на копию.
	withAuthor, err := r.onMessagesForwardMessages(ownerCtx, &tg.MessagesForwardMessagesRequest{
		FromPeer: inputPeerChannel(source),
		ToPeer:   inputPeerChannel(dest),
		ID:       []int{msgID},
		RandomID: []int64{9122002},
	})
	if err != nil {
		t.Fatalf("forward with author: %v", err)
	}
	if fc := factCheckOf(t, withAuthor); fc == nil || fc.Text.Text != "факт-чек пересылки" {
		t.Fatalf("forwarded post factcheck = %+v, want copied", fc)
	}
	withAuthorID := forwardedMessageID(t, withAuthor)

	// Пересылка БЕЗ автора (от своего имени, drop_author) — факт-чек слетает.
	withoutAuthor, err := r.onMessagesForwardMessages(ownerCtx, &tg.MessagesForwardMessagesRequest{
		FromPeer:   inputPeerChannel(source),
		ToPeer:     inputPeerChannel(dest),
		ID:         []int{msgID},
		RandomID:   []int64{9122003},
		DropAuthor: true,
	})
	if err != nil {
		t.Fatalf("forward without author: %v", err)
	}
	if fc := factCheckOf(t, withoutAuthor); fc != nil {
		t.Fatalf("drop_author post factcheck = %+v, want none", fc)
	}
	withoutAuthorID := forwardedMessageID(t, withoutAuthor)

	// Чтение из копий через getFactCheck подтверждает то же правило.
	history, err := r.deps.Channels.GetMessages(ownerCtx, owner.ID, dest.ID, []int{withAuthorID, withoutAuthorID})
	if err != nil {
		t.Fatalf("get destination history: %v", err)
	}
	if len(history.Messages) != 2 {
		t.Fatalf("destination history = %d messages, want 2", len(history.Messages))
	}
	for _, msg := range history.Messages {
		if msg.ID == withAuthorID {
			if msg.FactCheck == nil || msg.FactCheck.Text != "факт-чек пересылки" || msg.Forward == nil {
				t.Fatalf("forward-with-author copy = %+v, want factcheck+forward header", msg)
			}
		}
		if msg.ID == withoutAuthorID && msg.FactCheck != nil {
			t.Fatalf("drop_author copy carries factcheck: %+v", msg.FactCheck)
		}
	}
}

// forwardedMessageID достаёт id нового сообщения канала из updates пересылки.
func forwardedMessageID(t *testing.T, updates tg.UpdatesClass) int {
	t.Helper()
	tgUpdates, ok := updates.(*tg.Updates)
	if !ok {
		t.Fatalf("updates type %T, want *tg.Updates", updates)
	}
	for _, upd := range tgUpdates.Updates {
		if newMsg, ok := upd.(*tg.UpdateNewChannelMessage); ok {
			if msg, ok := newMsg.Message.(*tg.Message); ok {
				return msg.ID
			}
		}
	}
	t.Fatalf("forward updates missing UpdateNewChannelMessage")
	return 0
}
