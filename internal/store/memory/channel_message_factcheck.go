package memory

import (
        "context"
        "strings"
        "time"

        "telesrv/internal/domain"
)

// Раунд 64: факт-чеки постов каналов — память-реализация store.ChannelStore
// (GetChannelFactCheck / GetChannelFactChecks / SetChannelFactCheck).
// Поведение повторяет postgres: строка факта удаляется при снятии,
// выставление/снятие выдаёт updateEditChannelMessage через pts-событие
// edit_channel_message; право проверяет RPC-слой.

// factChecksLocked читает факт-чек поста (s.mu должен быть захвачен).
func (s *ChannelStore) factCheckLocked(channelID int64, msgID int) *domain.MessageFactCheck {
        if s.factChecks == nil {
                return nil
        }
        fc := s.factChecks[channelID][msgID]
        if fc == nil {
                return nil
        }
        clone := *fc
        clone.Entities = append([]domain.MessageEntity(nil), fc.Entities...)
        return &clone
}

// GetChannelFactCheck читает факт-чек одного поста. Отсутствие — (nil, false, nil).
func (s *ChannelStore) GetChannelFactCheck(_ context.Context, channelID int64, msgID int) (*domain.MessageFactCheck, bool, error) {
        if channelID <= 0 || msgID <= 0 {
                return nil, false, nil
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        fc := s.factCheckLocked(channelID, msgID)
        if fc == nil {
                return nil, false, nil
        }
        return fc, true, nil
}

// GetChannelFactChecks батчит факт-чеки постов одного канала.
func (s *ChannelStore) GetChannelFactChecks(_ context.Context, channelID int64, msgIDs []int) (map[int]*domain.MessageFactCheck, error) {
        out := make(map[int]*domain.MessageFactCheck, len(msgIDs))
        if channelID <= 0 || len(msgIDs) == 0 {
                return out, nil
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        for _, id := range msgIDs {
                if id <= 0 {
                        continue
                }
                if fc := s.factCheckLocked(channelID, id); fc != nil {
                        out[id] = fc
                }
        }
        return out, nil
}

// SetChannelFactCheck выставляет (Text != "") или снимает (Text == "") факт-чек
// поста канала. Право (factchecker, ботам — плюс service_account) проверяет
// RPC-слой; здесь только идемпотентность и pts-событие.
func (s *ChannelStore) SetChannelFactCheck(_ context.Context, req domain.SetChannelFactCheckRequest) (domain.EditChannelMessageResult, error) {
        if s == nil || req.UserID == 0 || req.ChannelID == 0 || req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
                return domain.EditChannelMessageResult{}, domain.ErrChannelInvalid
        }
        text := strings.TrimSpace(req.Text)
        if err := domain.ValidateFactCheckText(text); err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        channel, ok := s.channels[req.ChannelID]
        if !ok || channel.Deleted {
                return domain.EditChannelMessageResult{}, domain.ErrChannelInvalid
        }
        idx, found := s.findMessageIndexLocked(req.ChannelID, req.MsgID)
        if !found || s.messages[req.ChannelID][idx].Deleted {
                return domain.EditChannelMessageResult{}, domain.ErrMessageIDInvalid
        }
        msg := s.messages[req.ChannelID][idx]

        if text == "" {
                // Снятие факт-чека (messages.deleteFactCheck). Нет факт-чека —
                // идемпотентный no-op без pts-события.
                if s.factCheckLocked(req.ChannelID, req.MsgID) == nil {
                        return domain.EditChannelMessageResult{Channel: cloneChannel(channel), Message: cloneChannelMessage(msg)}, nil
                }
                if s.factChecks != nil {
                        delete(s.factChecks[req.ChannelID], req.MsgID)
                }
                msg.FactCheck = nil
                return s.commitFactCheckLocked(channel, msg, idx, req), nil
        }

        // Выставление/правка факт-чека.
        if s.factChecks == nil {
                s.factChecks = make(map[int64]map[int]*domain.MessageFactCheck)
        }
        if s.factChecks[req.ChannelID] == nil {
                s.factChecks[req.ChannelID] = make(map[int]*domain.MessageFactCheck)
        }
        s.factChecks[req.ChannelID][req.MsgID] = &domain.MessageFactCheck{
                Text:     text,
                Entities: append([]domain.MessageEntity(nil), req.Entities...),
                Hash:     domain.FactCheckHash("", text),
        }
        msg.FactCheck = s.factCheckLocked(req.ChannelID, req.MsgID)
        return s.commitFactCheckLocked(channel, msg, idx, req), nil
}

// commitFactCheckLocked резервирует pts, пишет durable-событие
// edit_channel_message и возвращает результат операции (s.mu захвачен).
// idx — индекс сообщения в s.messages[req.ChannelID].
func (s *ChannelStore) commitFactCheckLocked(channel domain.Channel, msg domain.ChannelMessage, idx int, req domain.SetChannelFactCheckRequest) domain.EditChannelMessageResult {
        date := req.Date
        if date <= 0 {
                date = int(time.Now().Unix())
        }
        pts := s.nextChannelPtsLocked(req.ChannelID)
        msg.Pts = pts
        s.messages[req.ChannelID][idx] = msg
        channel.Pts = pts
        s.channels[req.ChannelID] = channel
        event := domain.ChannelUpdateEvent{
                ChannelID:    req.ChannelID,
                Type:         domain.ChannelUpdateEditMessage,
                Pts:          pts,
                PtsCount:     1,
                Date:         msg.Date,
                Message:      cloneChannelMessage(msg),
                SenderUserID: req.UserID,
        }
        s.appendChannelEventLocked(event)
        return domain.EditChannelMessageResult{
                Channel:    cloneChannel(channel),
                Message:    cloneChannelMessage(msg),
                Event:      cloneChannelEvent(event),
                Recipients: s.activeMemberIDsLocked(req.ChannelID, 0, 0),
        }
}
