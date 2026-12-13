package postgres

import (
        "context"
        "errors"
        "fmt"
        "strings"

        "github.com/jackc/pgx/v5"

        "telesrv/internal/domain"
        "telesrv/internal/store/postgres/sqlcgen"
)

// Раунд 64: факт-чеки постов каналов (factCheck#b89bfccf). Документация:
// https://corefork.telegram.org/methods#working-with-fact-checks.
// Управление — только фактчекеры (users.factchecker; ботам — плюс
// service_account), чтение — все зрители: проекция message.factcheck
// подмешивается в каждый ответ с сообщением канала, плюс
// messages.getFactCheck для точечных запросов.

// GetChannelFactCheck читает факт-чек одного поста. Отсутствие строки —
// (nil, false, nil): пост без факт-чека — норма, не ошибка.
func (s *ChannelStore) GetChannelFactCheck(ctx context.Context, channelID int64, msgID int) (*domain.MessageFactCheck, bool, error) {
        checks, err := s.GetChannelFactChecks(ctx, channelID, []int{msgID})
        if err != nil {
                return nil, false, err
        }
        fc, ok := checks[msgID]
        if !ok {
                return nil, false, nil
        }
        return fc, true, nil
}

// GetChannelFactChecks батчит факт-чеки нескольких постов одного канала.
// Возвращает только существующие факт-чеки.
func (s *ChannelStore) GetChannelFactChecks(ctx context.Context, channelID int64, msgIDs []int) (map[int]*domain.MessageFactCheck, error) {
        out := make(map[int]*domain.MessageFactCheck, len(msgIDs))
        if s == nil || channelID <= 0 || len(msgIDs) == 0 {
                return out, nil
        }
        if len(msgIDs) > domain.MaxGetMessageIDs {
                msgIDs = msgIDs[:domain.MaxGetMessageIDs]
        }
        rows, err := s.db.Query(ctx, `
SELECT message_id, country, text, COALESCE(entities, '[]'::jsonb)::text
FROM channel_message_fact_checks
WHERE channel_id = $1 AND message_id = ANY($2::int[])`, channelID, msgIDs)
        if err != nil {
                return nil, fmt.Errorf("list channel fact checks: %w", err)
        }
        defer rows.Close()
        for rows.Next() {
                var msgID int
                var country, text, entitiesJSON string
                if err := rows.Scan(&msgID, &country, &text, &entitiesJSON); err != nil {
                        return nil, fmt.Errorf("scan channel fact check: %w", err)
                }
                entities, err := decodeMessageEntities(entitiesJSON)
                if err != nil {
                        return nil, err
                }
                out[msgID] = &domain.MessageFactCheck{
                        Country:  country,
                        Text:     text,
                        Entities: entities,
                        Hash:     domain.FactCheckHash(country, text),
                }
        }
        if err := rows.Err(); err != nil {
                return nil, fmt.Errorf("iterate channel fact checks: %w", err)
        }
        return out, nil
}

// populateChannelMessagesFactChecks навешивает факт-чеки на загруженные
// сообщения каналов (кросс-канальные (channel, message) пары одним
// запросом). Вызывается из populateChannelMessagesReactions — все
// read-пути сообщений каналов проходят через неё.
func (s *ChannelStore) populateChannelMessagesFactChecks(ctx context.Context, db sqlcgen.DBTX, messages []domain.ChannelMessage) error {
        if len(messages) == 0 {
                return nil
        }
        channelIDs := make([]int64, 0, len(messages))
        msgIDs := make([]int32, 0, len(messages))
        indexByMessage := make(map[int][]int, len(messages))
        for i := range messages {
                if messages[i].ChannelID == 0 || messages[i].ID <= 0 {
                        continue
                }
                indexByMessage[messages[i].ID] = append(indexByMessage[messages[i].ID], i)
                channelIDs = append(channelIDs, messages[i].ChannelID)
                msgIDs = append(msgIDs, int32(messages[i].ID))
        }
        if len(channelIDs) == 0 {
                return nil
        }
        rows, err := db.Query(ctx, `
SELECT channel_id, message_id, country, text, COALESCE(entities, '[]'::jsonb)::text
FROM channel_message_fact_checks
WHERE (channel_id, message_id) IN (SELECT * FROM unnest($1::bigint[], $2::int[]))`, channelIDs, msgIDs)
        if err != nil {
                return fmt.Errorf("populate channel fact checks: %w", err)
        }
        defer rows.Close()
        for rows.Next() {
                var channelID int64
                var msgID int
                var country, text, entitiesJSON string
                if err := rows.Scan(&channelID, &msgID, &country, &text, &entitiesJSON); err != nil {
                        return fmt.Errorf("scan channel fact check: %w", err)
                }
                entities, err := decodeMessageEntities(entitiesJSON)
                if err != nil {
                        return err
                }
                fc := &domain.MessageFactCheck{
                        Country:  country,
                        Text:     text,
                        Entities: entities,
                        Hash:     domain.FactCheckHash(country, text),
                }
                for _, i := range indexByMessage[msgID] {
                        if i >= len(messages) || messages[i].ChannelID != channelID {
                                continue
                        }
                        messages[i].FactCheck = fc
                }
        }
        if err := rows.Err(); err != nil {
                return fmt.Errorf("iterate channel fact checks: %w", err)
        }
        return nil
}

// SetChannelFactCheck выставляет (Text != "") или снимает (Text == "")
// факт-чек поста канала и выдаёт updateEditChannelMessage подписчикам:
// резерв pts + durable-событие edit_channel_message в одной транзакции,
// как EditChannelMessage. Ответ возвращается в виде
// domain.EditChannelMessageResult — RPC-слой строит echo-обновления
// (channelEditMessageUpdates) и fan-out (enqueueChannelEditMessageFanout)
// тем же механизмом, что и обычное редактирование сообщений.
func (s *ChannelStore) SetChannelFactCheck(ctx context.Context, req domain.SetChannelFactCheckRequest) (domain.EditChannelMessageResult, error) {
        if s == nil || req.UserID == 0 || req.ChannelID == 0 || req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
                return domain.EditChannelMessageResult{}, domain.ErrChannelInvalid
        }
        text := strings.TrimSpace(req.Text)
        if text == "" {
                // Пустой текст в editFactCheck не валиден на официальных серверах —
                // снятие факт-чека выполняет messages.deleteFactCheck. Но мы мягко
                // поддерживаем и пустой текст как удаление (единая точка входа для
                // будущих клиентов).
                return s.deleteChannelFactCheckTx(ctx, req)
        }
        if err := domain.ValidateFactCheckText(text); err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        entities, err := encodeMessageEntities(req.Entities)
        if err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        beginner, ok := s.db.(txBeginner)
        if !ok {
                return domain.EditChannelMessageResult{}, fmt.Errorf("set channel fact check: db does not support transactions")
        }
        tx, err := beginner.Begin(ctx)
        if err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("begin set channel fact check: %w", err)
        }
        committed := false
        defer func() {
                if !committed {
                        _ = tx.Rollback(ctx)
                }
        }()
        channel, err := s.channelByID(ctx, tx, req.ChannelID)
        if err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        msg, err := s.getChannelMessage(ctx, tx, req.ChannelID, req.MsgID)
        if err != nil {
                return domain.EditChannelMessageResult{}, domain.ErrMessageIDInvalid
        }
        if msg.Deleted {
                return domain.EditChannelMessageResult{}, domain.ErrMessageIDInvalid
        }
        date := req.Date
        if date <= 0 {
                date = nowUnix()
        }
        if _, err := tx.Exec(ctx, `
INSERT INTO channel_message_fact_checks (channel_id, message_id, country, text, entities, updated_by, updated_at)
VALUES ($1,$2,'',$3,$4::jsonb,$5,$6)
ON CONFLICT (channel_id, message_id) DO UPDATE SET
    country = '',
    text = $3,
    entities = $4::jsonb,
    updated_by = $5,
    updated_at = $6`,
                req.ChannelID, req.MsgID, text, string(entities), req.UserID, date); err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("upsert channel fact check: %w", err)
        }
        pts, err := s.reserveChannelPts(ctx, tx, req.ChannelID)
        if err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("allocate channel fact check pts: %w", err)
        }
        fc := &domain.MessageFactCheck{Text: text, Entities: append([]domain.MessageEntity(nil), req.Entities...), Hash: domain.FactCheckHash("", text)}
        msg.FactCheck = fc
        event := domain.ChannelUpdateEvent{
                ChannelID:    req.ChannelID,
                Type:         domain.ChannelUpdateEditMessage,
                Pts:          pts,
                PtsCount:     1,
                Date:         msg.Date,
                Message:      msg,
                SenderUserID: req.UserID,
        }
        if err := insertChannelEventTx(ctx, tx, event); err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        if _, err := tx.Exec(ctx, `UPDATE channels SET pts = $2, updated_at = now() WHERE id = $1`, req.ChannelID, pts); err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("update channel fact check pts: %w", err)
        }
        if err := tx.Commit(ctx); err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("commit channel fact check: %w", err)
        }
        committed = true
        recipients, _ := s.ListActiveChannelMemberIDs(ctx, req.UserID, req.ChannelID, 0)
        return domain.EditChannelMessageResult{Channel: channel, Message: msg, Event: event, Recipients: recipients}, nil
}

// deleteChannelFactCheckTx снимает факт-чек (единственный путь
// messages.deleteFactCheck): строка удаляется, пост рассылает
// updateEditChannelMessage без факт-чека. Отсутствие факт-чека — норма
// (возврат результата без изменения pts, как MESSAGE_ID_NOT_MODIFIED).
func (s *ChannelStore) deleteChannelFactCheckTx(ctx context.Context, req domain.SetChannelFactCheckRequest) (domain.EditChannelMessageResult, error) {
        beginner, ok := s.db.(txBeginner)
        if !ok {
                return domain.EditChannelMessageResult{}, fmt.Errorf("delete channel fact check: db does not support transactions")
        }
        tx, err := beginner.Begin(ctx)
        if err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("begin delete channel fact check: %w", err)
        }
        committed := false
        defer func() {
                if !committed {
                        _ = tx.Rollback(ctx)
                }
        }()
        channel, err := s.channelByID(ctx, tx, req.ChannelID)
        if err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        msg, err := s.getChannelMessage(ctx, tx, req.ChannelID, req.MsgID)
        if err != nil {
                return domain.EditChannelMessageResult{}, domain.ErrMessageIDInvalid
        }
        if msg.Deleted {
                return domain.EditChannelMessageResult{}, domain.ErrMessageIDInvalid
        }
        // Существование факт-чека проверяется DELETE ... RETURNING внутри
        // транзакции — идемпотентный no-op без pts-события, если снимать
        // нечего (пост без факт-чека).
        var existed int
        if err := tx.QueryRow(ctx, `DELETE FROM channel_message_fact_checks WHERE channel_id=$1 AND message_id=$2 RETURNING 1`,
                req.ChannelID, req.MsgID).Scan(&existed); err != nil {
                if !errors.Is(err, pgx.ErrNoRows) {
                        return domain.EditChannelMessageResult{}, fmt.Errorf("delete channel fact check: %w", err)
                }
                // Снимать нечего — идемпотентный no-op без pts-события.
                return domain.EditChannelMessageResult{Channel: channel, Message: msg, Recipients: nil}, nil
        }
        date := req.Date
        if date <= 0 {
                date = nowUnix()
        }
        pts, err := s.reserveChannelPts(ctx, tx, req.ChannelID)
        if err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("allocate channel fact check delete pts: %w", err)
        }
        msg.FactCheck = nil
        event := domain.ChannelUpdateEvent{
                ChannelID:    req.ChannelID,
                Type:         domain.ChannelUpdateEditMessage,
                Pts:          pts,
                PtsCount:     1,
                Date:         msg.Date,
                Message:      msg,
                SenderUserID: req.UserID,
        }
        if err := insertChannelEventTx(ctx, tx, event); err != nil {
                return domain.EditChannelMessageResult{}, err
        }
        if _, err := tx.Exec(ctx, `UPDATE channels SET pts = $2, updated_at = now() WHERE id = $1`, req.ChannelID, pts); err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("update channel fact check delete pts: %w", err)
        }
        if err := tx.Commit(ctx); err != nil {
                return domain.EditChannelMessageResult{}, fmt.Errorf("commit channel fact check delete: %w", err)
        }
        committed = true
        recipients, _ := s.ListActiveChannelMemberIDs(ctx, req.UserID, req.ChannelID, 0)
        return domain.EditChannelMessageResult{Channel: channel, Message: msg, Event: event, Recipients: recipients}, nil
}
