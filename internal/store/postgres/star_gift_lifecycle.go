package postgres

import (
        "context"
        "crypto/rand"
        "crypto/sha256"
        "encoding/binary"
        "encoding/hex"
        "errors"
        "fmt"
        "sort"
        "strconv"
        "strings"
        "time"

        "github.com/jackc/pgx/v5"
        "github.com/jackc/pgx/v5/pgtype"

        "telesrv/internal/domain"
        "telesrv/internal/store"
        "telesrv/internal/store/postgres/sqlcgen"
)

type StarGiftLifecycleStore struct {
        db               sqlcgen.DBTX
        messages         *MessageStore
        tonStartingGrant int64
        market           domain.StarGiftMarketPolicy
        priceLimits      domain.StarGiftPriceLimits
        craftDraw        func(int) (int, error)
        // recipientUnsavedFn — раунд 45: оценка настройки конфиденциальности
        // получателя подарка (privacyKeyStarGiftsAutoSave + исключения).
        // Вызывается на путях, где агрегат сам выдаёт сервисное сообщение
        // получателю (награды аукциона), и его результат задаёт флаг saved
        // сообщения. nil = сообщение остаётся скрытым из профиля до ручного
        // добавления (прежнее поведение).
        recipientUnsavedFn func(senderUserID int64, recipient domain.Peer) bool
}

type StarGiftLifecycleOption func(*StarGiftLifecycleStore)

func WithStarGiftMarketPolicy(policy domain.StarGiftMarketPolicy) StarGiftLifecycleOption {
        return func(s *StarGiftLifecycleStore) {
                if policy.Valid() {
                        s.market = policy
                }
        }
}

// WithStarGiftPriceLimits включает серверные лимиты цены листингов и офферов
// (раунд 20). По умолчанию лимиты выключены (нулевая структура ничего не
// запрещает), чтобы интеграционные тесты и legacy-развёртывания сохраняли
// поведение; прод-конструктор передаёт значения из конфига.
func WithStarGiftPriceLimits(limits domain.StarGiftPriceLimits) StarGiftLifecycleOption {
        return func(s *StarGiftLifecycleStore) {
                if limits.Valid() {
                        s.priceLimits = limits
                }
        }
}

// WithStarGiftCraftDraw replaces the cryptographically random craft draw.
// It exists so integration tests can cover both terminal outcomes without
// probabilistic retries; production constructors use defaultStarGiftCraftDraw.
func WithStarGiftCraftDraw(draw func(int) (int, error)) StarGiftLifecycleOption {
        return func(s *StarGiftLifecycleStore) {
                if draw != nil {
                        s.craftDraw = draw
                }
        }
}

// WithStarGiftRecipientUnsavedEvaluator подключает оценку приватности
// получателя (privacyKeyStarGiftsAutoSave) к путям store-уровня, выдающим
// сервисные сообщения напрямую (награды аукциона). Прод-конструктор передаёт
// privacy-сервис; тесты могут задать детерминированную заглушку.
func WithStarGiftRecipientUnsavedEvaluator(fn func(senderUserID int64, recipient domain.Peer) bool) StarGiftLifecycleOption {
        return func(s *StarGiftLifecycleStore) {
                if fn != nil {
                        s.recipientUnsavedFn = fn
                }
        }
}

func NewStarGiftLifecycleStore(db sqlcgen.DBTX, messages *MessageStore, tonStartingGrant int64, opts ...StarGiftLifecycleOption) *StarGiftLifecycleStore {
        if tonStartingGrant < 0 {
                tonStartingGrant = 0
        }
        s := &StarGiftLifecycleStore{db: db, messages: messages, tonStartingGrant: tonStartingGrant,
                market:    domain.StarGiftMarketPolicy{StarsProceedsPermille: 1000, TONProceedsPermille: 1000},
                craftDraw: defaultStarGiftCraftDraw}
        for _, opt := range opts {
                opt(s)
        }
        return s
}

// ConvertStarGift owns the complete conversion aggregate: saved-gift terminal
// state, collection membership, owner-scoped Stars balance and transaction log.
// A channel conversion credits the channel ledger, never ActorUserID's personal
// balance. No external payment or blockchain system participates.
func (s *StarGiftLifecycleStore) ConvertStarGift(ctx context.Context, req domain.StarGiftConvertRequest) (domain.StarGiftConvertResult, error) {
        if s == nil || s.db == nil || req.ActorUserID <= 0 || !req.Ref.Valid() || req.Date <= 0 {
                return domain.StarGiftConvertResult{}, domain.ErrStarGiftNotFound
        }
        if req.Ref.Owner.Type == domain.PeerTypeUser && req.Ref.Owner.ID != req.ActorUserID {
                return domain.StarGiftConvertResult{}, domain.ErrStarGiftOwnerInvalid
        }
        if !validLifecyclePeer(req.Ref.Owner) {
                return domain.StarGiftConvertResult{}, domain.ErrStarGiftOwnerInvalid
        }

        var result domain.StarGiftConvertResult
        err := withTx(ctx, s.db, "convert star gift aggregate", func(tx pgx.Tx) error {
                if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, starGiftCollectionLockKey(req.Ref.Owner)); err != nil {
                        return fmt.Errorf("lock star gift owner collections: %w", err)
                }
                saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
                if err != nil {
                        return err
                }
                if saved.Converted || saved.LifecycleStatus == domain.StarGiftLifecycleConverted {
                        return domain.ErrStarGiftAlreadyConverted
                }
                if !saved.LifecycleStatus.Live() || saved.UniqueGiftID != 0 {
                        return domain.ErrStarGiftAlreadyUpgraded
                }
                // Предоплаченное улучшение — обязательный entitlement «Распаковать»:
                // конвертировать такой подарок в звёзды нельзя (STARGIFT_INVALID).
                if saved.PrepaidUpgradeStars > 0 {
                        return domain.ErrStarGiftUnavailable
                }
                // Не-конвертируемый подарок (в сообщении нет ветки «обменять на
                // звёзды») уничтожать через конвертацию нельзя.
                if saved.ConvertStars <= 0 {
                        return domain.ErrStarGiftUnavailable
                }

                from := domain.Peer{Type: domain.PeerTypeUser, ID: saved.FromUserID}
                amount := saved.ConvertStars
                var balanceAfter int64
                switch saved.Owner.Type {
                case domain.PeerTypeUser:
                        if amount > 0 {
                                // Раунд 30: без английского текста — клиент по reason='gift_convert'
                                // + stargift рисует «продажу подарка» и сумму самостоятельно.
                                if err := s.creditLifecycleAmount(ctx, tx, saved.Owner.ID,
                                        domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: amount},
                                        domain.StarsReasonGiftConvert, from, req.Date, "",
                                        starsLedgerExtra{giftID: saved.GiftID}); err != nil {
                                        return err
                                }
                        }
                        if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM stars_balances WHERE user_id=$1),0)`, saved.Owner.ID).Scan(&balanceAfter); err != nil {
                                return err
                        }
                case domain.PeerTypeChannel:
                        if amount > 0 {
                                if err := tx.QueryRow(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,$2)
                                        ON CONFLICT(channel_id) DO UPDATE SET balance=channel_stars_balances.balance+EXCLUDED.balance,updated_at=now()
                                        RETURNING balance`, saved.Owner.ID, amount).Scan(&balanceAfter); err != nil {
                                        return fmt.Errorf("credit channel star gift conversion: %w", err)
                                }
                                if _, err := tx.Exec(ctx, `INSERT INTO channel_stars_transactions
                                        (channel_id,actor_user_id,amount,reason,peer_type,peer_id,gift_id,gift_is_unique,date,transaction_id)
                                        VALUES($1,$2,$3,$4,$5,$6,$7,false,$8,$9)`, saved.Owner.ID, req.ActorUserID, amount,
                                        string(domain.StarsReasonGiftConvert), string(from.Type), from.ID, saved.GiftID, req.Date,
                                        domain.NewStarsTransactionID(false)); err != nil {
                                        return fmt.Errorf("record channel star gift conversion: %w", err)
                                }
                        } else if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, saved.Owner.ID).Scan(&balanceAfter); err != nil {
                                return err
                        }
                }

                if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts
                        SET converted=true,lifecycle_status='converted',unsaved=true,pinned_order=0
                        WHERE id=$1`, saved.ID); err != nil {
                        return fmt.Errorf("mark star gift converted: %w", err)
                }
                // Раунд 41: конвертация редкого подарка, у каталога которого есть
                // улучшения (активный опубликованный пул коллекционных атрибутов),
                // уменьшает счётчик выпущенных улучшений на 1 — слот улучшения
                // освобождается для последующих улучшений (клиент рисует кнопку
                // улучшения по issued < supply_total).
                if err := releaseUpgradeSlotOnConvertTx(ctx, tx, saved.GiftID); err != nil {
                        return err
                }
                if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `INSERT INTO star_gift_conversions
                        (saved_gift_id,actor_user_id,owner_peer_type,owner_peer_id,amount,balance_after,converted_at)
                        VALUES($1,$2,$3,$4,$5,$6,$7)`, saved.ID, req.ActorUserID, string(saved.Owner.Type),
                        saved.Owner.ID, amount, balanceAfter, req.Date); err != nil {
                        return fmt.Errorf("record star gift conversion command: %w", err)
                }
                saved.Converted = true
                saved.LifecycleStatus = domain.StarGiftLifecycleConverted
                saved.Unsaved = true
                saved.PinnedOrder = 0
                saved.CollectionIDs = nil
                result = domain.StarGiftConvertResult{Saved: saved, OwnerBalance: balanceAfter}
                // Редактируем исходное сервисное сообщение о подарке (обе копии):
                // converted=true + convert_stars — клиент перерисовывает подпись в
                // «Вы обменяли подарок на N звёзд» (получатель) / «{user} обменял…»
                // без перезапуска диалога, ровно как на официальных серверах.
                if err := s.editConvertedStarGiftMessagesTx(ctx, tx, saved, amount, req.Date); err != nil {
                        return err
                }
                // Раунд 23 (дамп 168414): у канальных подарков конвертация обновляет и
                // сервисные уведомления владельцу/админам в чате «Telegram»:
                // converted=true, saved=false, convert_stars — как на официальном
                // сервере (сообщение остаётся, флаги внутри messageActionStarGift
                // переписываются).
                if err := s.editConvertedChannelStarGiftNotificationsTx(ctx, tx, saved, amount, req.Date); err != nil {
                        return err
                }
                return nil
        })
        if err != nil {
                return domain.StarGiftConvertResult{}, err
        }
        return result, nil
}

// editConvertedStarGiftMessagesTx переписывает обе проекции исходного
// сервисного сообщения messageActionStarGift (копия получателя и копия
// отправителя) после конвертации подарка в звёзды: converted=true и
// convert_stars=сумма конвертации. Клиент по этим флагам сам перерисовывает
// подпись в «Вы обменяли подарок на N звёзд» (получатель) / «{user} обменял
// этот подарок на N звёзд» (отправитель, лист подарков), как на официальных
// серверах. Каждому видимому боксу выделяется свой pts и durable edit-event.
// Канальные подарки и подарки без живого бокса пропускаются: их
// конвертация уже зафиксирована агрегатом.
func (s *StarGiftLifecycleStore) editConvertedStarGiftMessagesTx(
        ctx context.Context,
        tx pgx.Tx,
        saved domain.SavedStarGift,
        convertStars int64,
        date int,
) error {
        if s == nil || s.messages == nil || date <= 0 || saved.ID <= 0 ||
                saved.Owner.Type != domain.PeerTypeUser || saved.Owner.ID <= 0 || saved.MsgID <= 0 {
                return nil
        }
        q := sqlcgen.New(tx)
        var peerType string
        var peerID int64
        err := tx.QueryRow(ctx, `
SELECT peer_type,peer_id FROM message_boxes
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted
FOR UPDATE`, saved.Owner.ID, saved.MsgID).Scan(&peerType, &peerID)
        if errors.Is(err, pgx.ErrNoRows) {
                return nil
        }
        if err != nil {
                return fmt.Errorf("lock converted star gift message: %w", err)
        }
        if peerType != string(domain.PeerTypeUser) || peerID <= 0 {
                return nil
        }
        target, err := q.GetMessageBoxForEdit(ctx, sqlcgen.GetMessageBoxForEditParams{
                OwnerUserID: saved.Owner.ID, BoxID: int32(saved.MsgID), PeerType: peerType, PeerID: peerID,
        })
        if err != nil {
                return fmt.Errorf("load converted star gift message: %w", err)
        }
        boxes, err := q.ListVisibleMessageBoxesByPrivateMessage(ctx, sqlcgen.ListVisibleMessageBoxesByPrivateMessageParams{
                OwnerUserIds:    privateMessageOwnerIDs(saved.Owner.ID, peerID),
                MessageSenderID: target.MessageSenderID, PrivateMessageID: target.PrivateMessageID,
        })
        if err != nil {
                return fmt.Errorf("list converted star gift message boxes: %w", err)
        }
        var privateMediaJSON []byte
        for _, box := range boxes {
                media, err := decodeMessageMedia(box.MediaJson)
                if err != nil {
                        return fmt.Errorf("decode converted star gift message media: %w", err)
                }
                action := privateStarGiftAction(media)
                if action == nil || action.GiftID != saved.GiftID {
                        // Чужое действие в том же логическом сообщении — не наша проекция.
                        continue
                }
                action.Converted = true
                action.ConvertStars = convertStars
                // Раунд 42: подарок уничтожен — кнопка «Улучшить» в сервисном
                // сообщении больше не имеет смысла (официальный сервер снимает
                // can_upgrade при конвертации, иначе клиент рисует неработающую
                // кнопку апгрейда), хэш предоплаты тоже снимается. Клиент по
                // converted=true + convert_stars перерисовывает подпись в
                // «Вы обменяли подарок на N звёзд».
                action.CanUpgrade = false
                action.PrepaidUpgradeHash = ""
                mediaJSON, err := encodeMessageMedia(media)
                if err != nil {
                        return fmt.Errorf("encode converted star gift message media: %w", err)
                }
                pts, err := s.messages.reservePts(ctx, tx, box.OwnerUserID)
                if err != nil {
                        return fmt.Errorf("allocate converted star gift pts: %w", err)
                }
                tag, err := tx.Exec(ctx, `
UPDATE message_boxes SET media=$3,pts=$4
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted`, box.OwnerUserID, box.BoxID, mediaJSON, int32(pts))
                if err != nil {
                        return fmt.Errorf("update converted star gift message box: %w", err)
                }
                if tag.RowsAffected() != 1 {
                        return fmt.Errorf("update converted star gift message box lost row")
                }
                msg, err := messageFromVisibleBoxRow(box)
                if err != nil {
                        return err
                }
                msg.Media = media
                msg.Pts = pts
                if err := replaceMessageBoxMediaIndexTx(ctx, tx, msg.OwnerUserID, msg.Peer.ID, msg.ID, msg.Date, msg.Media, msg.Entities); err != nil {
                        return err
                }
                event := domain.UpdateEvent{UserID: msg.OwnerUserID, Type: domain.UpdateEventEditMessage,
                        Pts: pts, PtsCount: 1, Date: date, Message: msg}
                if err := appendUserUpdateEvent(ctx, tx, q, msg.OwnerUserID, event); err != nil {
                        return fmt.Errorf("append converted star gift edit event: %w", err)
                }
                if err := enqueueDispatch(ctx, q, sqlcgen.EnqueueDispatchParams{
                        TargetUserID: msg.OwnerUserID, Pts: int32(pts), EventType: string(domain.UpdateEventEditMessage),
                        ExcludeAuthKeyID: 0, ExcludeSessionID: 0,
                }); err != nil {
                        return fmt.Errorf("enqueue converted star gift edit: %w", err)
                }
                if box.OwnerUserID == box.MessageSenderID || len(privateMediaJSON) == 0 {
                        privateMediaJSON, err = encodeSharedPrivateStarGiftMedia(media)
                        if err != nil {
                                return err
                        }
                }
        }
        if len(privateMediaJSON) == 0 {
                return nil
        }
        if _, err := tx.Exec(ctx, `
UPDATE private_messages SET media=$3
WHERE sender_user_id=$1 AND id=$2`, target.MessageSenderID, target.PrivateMessageID, privateMediaJSON); err != nil {
                return fmt.Errorf("update converted star gift private media: %w", err)
        }
        return nil
}

// editConvertedChannelStarGiftNotificationsTx переписывает сервисные
// уведомления владельцу/админам канала о подарке, конвертированном в звёзды
// (раунд 23, дамп 168414): converted=true, saved=false, convert_stars. Каждый
// получатель уведомления владеет собственным приватным сообщением от «Telegram»,
// зарегистрированным в star_gift_user_message_refs при доставке.
func (s *StarGiftLifecycleStore) editConvertedChannelStarGiftNotificationsTx(
        ctx context.Context,
        tx pgx.Tx,
        saved domain.SavedStarGift,
        convertStars int64,
        date int,
) error {
        if s == nil || s.messages == nil || date <= 0 || saved.ID <= 0 ||
                saved.Owner.Type != domain.PeerTypeChannel || saved.Owner.ID <= 0 {
                return nil
        }
        refs, err := tx.Query(ctx, `
SELECT owner_user_id,msg_id FROM star_gift_user_message_refs
WHERE saved_gift_id=$1 AND msg_id>0`, saved.ID)
        if err != nil {
                return fmt.Errorf("list converted channel star gift notification refs: %w", err)
        }
        type notificationRef struct {
                ownerUserID int64
                msgID       int
        }
        targets := make([]notificationRef, 0)
        for refs.Next() {
                var ref notificationRef
                if err := refs.Scan(&ref.ownerUserID, &ref.msgID); err != nil {
                        refs.Close()
                        return fmt.Errorf("scan converted channel star gift notification refs: %w", err)
                }
                targets = append(targets, ref)
        }
        if err := refs.Err(); err != nil {
                refs.Close()
                return fmt.Errorf("converted channel star gift notification refs: %w", err)
        }
        refs.Close()
        if len(targets) == 0 {
                return nil
        }
        q := sqlcgen.New(tx)
        for _, ref := range targets {
                var peerType string
                var peerID int64
                err := tx.QueryRow(ctx, `
SELECT peer_type,peer_id FROM message_boxes
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted
FOR UPDATE`, ref.ownerUserID, ref.msgID).Scan(&peerType, &peerID)
                if errors.Is(err, pgx.ErrNoRows) {
                        continue
                }
                if err != nil {
                        return fmt.Errorf("lock converted channel star gift notification: %w", err)
                }
                if peerType != string(domain.PeerTypeUser) || peerID <= 0 {
                        continue
                }
                target, err := q.GetMessageBoxForEdit(ctx, sqlcgen.GetMessageBoxForEditParams{
                        OwnerUserID: ref.ownerUserID, BoxID: int32(ref.msgID), PeerType: peerType, PeerID: peerID,
                })
                if err != nil {
                        return fmt.Errorf("load converted channel star gift notification: %w", err)
                }
                media, err := decodeMessageMedia(target.MediaJson)
                if err != nil {
                        return fmt.Errorf("decode converted channel star gift notification: %w", err)
                }
                action := privateStarGiftAction(media)
                if action == nil || action.GiftID != saved.GiftID || action.Converted {
                        continue
                }
                action.Converted = true
                action.Saved = false
                action.ConvertStars = convertStars
                // Раунд 42: канал — кнопка апгрейда у уничтоженного подарка тоже
                // снимается (иначе «Telegram»-уведомление рисует мёртвую кнопку).
                action.CanUpgrade = false
                action.PrepaidUpgradeHash = ""
                mediaJSON, err := encodeMessageMedia(media)
                if err != nil {
                        return fmt.Errorf("encode converted channel star gift notification: %w", err)
                }
                pts, err := s.messages.reservePts(ctx, tx, ref.ownerUserID)
                if err != nil {
                        return fmt.Errorf("allocate converted channel star gift pts: %w", err)
                }
                tag, err := tx.Exec(ctx, `
UPDATE message_boxes SET media=$3,pts=$4
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted`, ref.ownerUserID, ref.msgID, mediaJSON, int32(pts))
                if err != nil {
                        return fmt.Errorf("update converted channel star gift notification box: %w", err)
                }
                if tag.RowsAffected() != 1 {
                        return fmt.Errorf("update converted channel star gift notification box lost row")
                }
                if _, err := tx.Exec(ctx, `
UPDATE private_messages SET media=$3
WHERE sender_user_id=$1 AND id=$2`, target.MessageSenderID, target.PrivateMessageID, mediaJSON); err != nil {
                        return fmt.Errorf("update converted channel star gift notification private media: %w", err)
                }
                boxes, err := q.ListVisibleMessageBoxesByPrivateMessage(ctx, sqlcgen.ListVisibleMessageBoxesByPrivateMessageParams{
                        OwnerUserIds:    privateMessageOwnerIDs(ref.ownerUserID, peerID),
                        MessageSenderID: target.MessageSenderID, PrivateMessageID: target.PrivateMessageID,
                })
                if err != nil {
                        return fmt.Errorf("list converted channel star gift notification boxes: %w", err)
                }
                for _, box := range boxes {
                        if box.OwnerUserID != ref.ownerUserID {
                                continue
                        }
                        msg, err := messageFromVisibleBoxRow(box)
                        if err != nil {
                                return err
                        }
                        msg.Media = media
                        msg.Pts = pts
                        if err := replaceMessageBoxMediaIndexTx(ctx, tx, msg.OwnerUserID, msg.Peer.ID, msg.ID, msg.Date, msg.Media, msg.Entities); err != nil {
                                return err
                        }
                        event := domain.UpdateEvent{UserID: msg.OwnerUserID, Type: domain.UpdateEventEditMessage,
                                Pts: pts, PtsCount: 1, Date: date, Message: msg}
                        if err := appendUserUpdateEvent(ctx, tx, q, msg.OwnerUserID, event); err != nil {
                                return fmt.Errorf("append converted channel star gift edit event: %w", err)
                        }
                        if err := enqueueDispatch(ctx, q, sqlcgen.EnqueueDispatchParams{
                                TargetUserID: msg.OwnerUserID, Pts: int32(pts), EventType: string(domain.UpdateEventEditMessage),
                                ExcludeAuthKeyID: 0, ExcludeSessionID: 0,
                        }); err != nil {
                                return fmt.Errorf("enqueue converted channel star gift edit: %w", err)
                        }
                }
        }
        return nil
}

// classifyResalePrice проверяет цену листинга/оффера против настроенных лимитов
// (раунд 20) и возвращает точную доменную ошибку для маппинга в
// RESELL_STARS_TOO_FEW / RESELL_STARS_TOO_MUCH. Лимиты с нулевой границей не
// действуют; при выключенной политике (нулевая структура) цена всегда проходит.
func (s *StarGiftLifecycleStore) classifyResalePrice(currency domain.StarGiftCurrency, amount int64) error {
        if s == nil || s.priceLimits.Allows(currency, amount) {
                return nil
        }
        min := s.priceLimits.StarsMin
        if currency == domain.StarGiftCurrencyTON {
                min = s.priceLimits.TonMin
        }
        if min > 0 && amount < min {
                return domain.ErrStarGiftResalePriceTooLow
        }
        return domain.ErrStarGiftResalePriceTooHigh
}

// classifyResalePriceMax проверяет цену против ТОЛЬКО верхней границы
// настроенных лимитов (раунд 21) и возвращает точную доменную ошибку для
// маппинга в RESELL_STARS_TOO_MUCH. Применяется к предложениям сделки:
// нижняя граница маркета на офферы не действует (лимит минимальной цены
// предложения снят). Верхняя граница 0 не проверяется.
func (s *StarGiftLifecycleStore) classifyResalePriceMax(currency domain.StarGiftCurrency, amount int64) error {
        if s == nil {
                return nil
        }
        max := s.priceLimits.StarsMax
        if currency == domain.StarGiftCurrencyTON {
                max = s.priceLimits.TonMax
        }
        if max > 0 && amount > max {
                return domain.ErrStarGiftResalePriceTooHigh
        }
        return nil
}

// editStarGiftOfferMessageStateTx обновляет ОБЕ проекции исходного сервисного
// сообщения-оффера (box продавца offer_msg_id и копию покупателя в том же
// приватном диалоге): после решения продавца Accepted/Declined клиент
// показывает статус («принял»/«отклонил») вместо обратного отсчёта, а кнопки
// Accept/Decline у продавца пропадают (раунд 20). Редактирование выполняется
// тем же механизмом, что и правка messageActionStarGift при конвертации:
// перезапись media обеих проекций, pts, media-индекс и durable-событие
// updateEditMessage для онлайна и difference.
func (s *StarGiftLifecycleStore) editStarGiftOfferMessageStateTx(
        ctx context.Context,
        tx pgx.Tx,
        ownerUserID int64,
        offerMsgID int,
        accepted, declined bool,
        date int,
) error {
        if s == nil || s.messages == nil || date <= 0 || ownerUserID <= 0 || offerMsgID <= 0 {
                return nil
        }
        q := sqlcgen.New(tx)
        var peerType string
        var peerID int64
        err := tx.QueryRow(ctx, `
SELECT peer_type,peer_id FROM message_boxes
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted
FOR UPDATE`, ownerUserID, offerMsgID).Scan(&peerType, &peerID)
        if errors.Is(err, pgx.ErrNoRows) {
                return nil
        }
        if err != nil {
                return fmt.Errorf("lock star gift offer message: %w", err)
        }
        if peerType != string(domain.PeerTypeUser) || peerID <= 0 {
                return nil
        }
        target, err := q.GetMessageBoxForEdit(ctx, sqlcgen.GetMessageBoxForEditParams{
                OwnerUserID: ownerUserID, BoxID: int32(offerMsgID), PeerType: peerType, PeerID: peerID,
        })
        if err != nil {
                return fmt.Errorf("load star gift offer message: %w", err)
        }
        boxes, err := q.ListVisibleMessageBoxesByPrivateMessage(ctx, sqlcgen.ListVisibleMessageBoxesByPrivateMessageParams{
                OwnerUserIds:    privateMessageOwnerIDs(ownerUserID, peerID),
                MessageSenderID: target.MessageSenderID, PrivateMessageID: target.PrivateMessageID,
        })
        if err != nil {
                return fmt.Errorf("list star gift offer message boxes: %w", err)
        }
        var privateMediaJSON []byte
        for _, box := range boxes {
                media, err := decodeMessageMedia(box.MediaJson)
                if err != nil {
                        return fmt.Errorf("decode star gift offer message media: %w", err)
                }
                if media.ServiceAction == nil || media.ServiceAction.StarGiftOffer == nil {
                        // Не проекция оффера (историческая правка/чужое действие в том
                        // же логическом сообщении) — оставляем как есть.
                        continue
                }
                media.ServiceAction.StarGiftOffer.Accepted = accepted
                media.ServiceAction.StarGiftOffer.Declined = declined
                mediaJSON, err := encodeMessageMedia(media)
                if err != nil {
                        return fmt.Errorf("encode star gift offer message media: %w", err)
                }
                pts, err := s.messages.reservePts(ctx, tx, box.OwnerUserID)
                if err != nil {
                        return fmt.Errorf("allocate star gift offer pts: %w", err)
                }
                tag, err := tx.Exec(ctx, `
UPDATE message_boxes SET media=$3,pts=$4
WHERE owner_user_id=$1 AND box_id=$2 AND NOT deleted`, box.OwnerUserID, box.BoxID, mediaJSON, int32(pts))
                if err != nil {
                        return fmt.Errorf("update star gift offer message box: %w", err)
                }
                if tag.RowsAffected() != 1 {
                        return fmt.Errorf("update star gift offer message box lost row")
                }
                msg, err := messageFromVisibleBoxRow(box)
                if err != nil {
                        return err
                }
                msg.Media = media
                msg.Pts = pts
                if err := replaceMessageBoxMediaIndexTx(ctx, tx, msg.OwnerUserID, msg.Peer.ID, msg.ID, msg.Date, msg.Media, msg.Entities); err != nil {
                        return err
                }
                event := domain.UpdateEvent{UserID: msg.OwnerUserID, Type: domain.UpdateEventEditMessage,
                        Pts: pts, PtsCount: 1, Date: date, Message: msg}
                if err := appendUserUpdateEvent(ctx, tx, q, msg.OwnerUserID, event); err != nil {
                        return fmt.Errorf("append star gift offer edit event: %w", err)
                }
                if err := enqueueDispatch(ctx, q, sqlcgen.EnqueueDispatchParams{
                        TargetUserID: msg.OwnerUserID, Pts: int32(pts), EventType: string(domain.UpdateEventEditMessage),
                        ExcludeAuthKeyID: 0, ExcludeSessionID: 0,
                }); err != nil {
                        return fmt.Errorf("enqueue star gift offer edit: %w", err)
                }
                // Действие оффера одинаково для обеих сторон — общая строка
                // private_messages обновляется той же правкой.
                if box.OwnerUserID == box.MessageSenderID || len(privateMediaJSON) == 0 {
                        privateMediaJSON, err = encodeSharedPrivateStarGiftMedia(media)
                        if err != nil {
                                return err
                        }
                }
        }
        if len(privateMediaJSON) == 0 {
                return nil
        }
        if _, err := tx.Exec(ctx, `
UPDATE private_messages SET media=$3
WHERE sender_user_id=$1 AND id=$2`, target.MessageSenderID, target.PrivateMessageID, privateMediaJSON); err != nil {
                return fmt.Errorf("update star gift offer private media: %w", err)
        }
        return nil
}

// resalePaymentMatchesListing проверяет оплату покупателя против листинга:
// точное совпадение валюты и суммы, либо TON-оплата серверного эквивалента
// листинга в звёздах (листинг в звёздах принимает обе валюты; листинг в
// TON — resale_ton_only — оплачивается только нанотонами).
func resalePaymentMatchesListing(listingCurrency string, listingAmount int64, payment domain.StarGiftAmount) bool {
        if listingAmount <= 0 || !payment.Valid() {
                return false
        }
        if listingCurrency == string(payment.Currency) {
                return listingAmount == payment.Amount
        }
        if listingCurrency == string(domain.StarGiftCurrencyStars) && payment.Currency == domain.StarGiftCurrencyTON {
                return payment.Amount == domain.CurrentStarGiftExchangeRate().TonForStars(listingAmount)
        }
        return false
}

func (s *StarGiftLifecycleStore) ListResaleStarGifts(ctx context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error) {
        if s == nil || s.db == nil || filter.GiftID <= 0 || filter.Limit <= 0 || filter.Limit > domain.MaxSavedStarGiftsLimit ||
                filter.SortByPrice && filter.SortByNum || len(filter.Offset) > domain.MaxStarGiftsOffsetBytes {
                return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
        }
        conditions := []string{"u.gift_id=$1", "NOT u.burned", "u.owner_address=''"}
        args := []any{filter.GiftID}
        nextArg := func(value any) string {
                args = append(args, value)
                return "$" + strconv.Itoa(len(args))
        }
        if filter.StarsOnly {
                conditions = append(conditions, "l.currency='XTR'")
        }
        if filter.ForCraft {
                conditions = append(conditions, `u.craft_chance_permille>0 AND EXISTS (
SELECT 1 FROM star_gift_collectible_models model
WHERE model.collectible_revision_id=u.collectible_revision_id AND model.crafted)`)
        }
        if len(filter.ModelIDs) > 0 {
                conditions = append(conditions, "u.model_attribute_id IN (SELECT id FROM star_gift_collectible_models WHERE document_id=ANY("+nextArg(filter.ModelIDs)+"::bigint[]))")
        }
        if len(filter.PatternIDs) > 0 {
                conditions = append(conditions, "u.pattern_attribute_id IN (SELECT id FROM star_gift_collectible_patterns WHERE document_id=ANY("+nextArg(filter.PatternIDs)+"::bigint[]))")
        }
        if len(filter.BackdropIDs) > 0 {
                conditions = append(conditions, "u.backdrop_attribute_id IN (SELECT id FROM star_gift_collectible_backdrops WHERE backdrop_id::bigint=ANY("+nextArg(filter.BackdropIDs)+"::bigint[]))")
        }
        // Рынок смешивает листинги в звёздах и в TON: единая сортировка по цене
        // использует звёздный эквивалент (ceil(amount*stars_units/nanoton_units)),
        // тот же курс, что и при оплате (domain.StarGiftExchangeRate).
        rate := domain.CurrentStarGiftExchangeRate()
        starsPrice := fmt.Sprintf("CASE WHEN l.currency='TON' THEN ceil(l.amount*%d::numeric/%d) ELSE l.amount END",
                rate.StarsUnits, rate.NanotonUnits)
        order := "l.updated_at DESC, u.id DESC"
        if filter.SortByPrice {
                order = starsPrice + ", u.id"
        } else if filter.SortByNum {
                order = "u.num, u.id"
        }
        filterArgsEnd := len(args) // аргументы фильтров; курсорные добавляются ниже
        // Раунд 28: cursor-условие пагинации живёт ОТДЕЛЬНО от фильтров. Оно
        // участвует только в выборке страницы; COUNT обязан считать ВСЕ листинги,
        // подходящие под фильтры, без учёта курсора — payments.resaleStarGifts.count
        // по официальной схеме это «total number of results», а не остаток страницы.
        // Раньше курсор попадал в COUNT: клиент получал на каждой странице
        // уменьшающееся число (100 -> 90 -> ...), счётчик маркета «прыгал»
        // (70 -> 55), а грид останавливался, как только загруженных карточек
        // становилось больше последнего пришедшего count'а — «на маркете
        // видно только 60 из 100».
        var cursorConditions []string
        if filter.Offset != "" {
                parts := strings.Split(filter.Offset, ":")
                if len(parts) != 3 {
                        return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
                }
                value, valueErr := strconv.ParseInt(parts[1], 10, 64)
                id, idErr := strconv.ParseInt(parts[2], 10, 64)
                if valueErr != nil || idErr != nil || value < 0 || id <= 0 {
                        return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
                }
                switch {
                case filter.SortByPrice && parts[0] == "p":
                        p1, p2 := nextArg(value), nextArg(id)
                        cursorConditions = append(cursorConditions, "("+starsPrice+",u.id)>("+p1+","+p2+")")
                case filter.SortByNum && parts[0] == "n":
                        p1, p2 := nextArg(value), nextArg(id)
                        cursorConditions = append(cursorConditions, "(u.num,u.id)>("+p1+","+p2+")")
                case !filter.SortByPrice && !filter.SortByNum && parts[0] == "d":
                        p1, p2 := nextArg(value), nextArg(id)
                        cursorConditions = append(cursorConditions, "(l.updated_at,u.id)<("+p1+","+p2+")")
                default:
                        return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
                }
        }
        where := strings.Join(conditions, " AND ")
        pageWhere := where
        if len(cursorConditions) > 0 {
                pageWhere = where + " AND " + strings.Join(cursorConditions, " AND ")
        }
        var total int
        if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id WHERE `+where, args[:filterArgsEnd]...).Scan(&total); err != nil {
                return domain.StarGiftResalePage{}, fmt.Errorf("count resale star gifts: %w", err)
        }
        limitArg := nextArg(filter.Limit + 1)
        rows, err := s.db.Query(ctx, `SELECT u.id,l.amount,l.updated_at,u.num,`+starsPrice+`
FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
WHERE `+pageWhere+` ORDER BY `+order+` LIMIT `+limitArg, args...)
        if err != nil {
                return domain.StarGiftResalePage{}, fmt.Errorf("list resale star gifts: %w", err)
        }
        defer rows.Close()
        type listedID struct {
                id, amount   int64
                updated, num int
                price        int64
        }
        listed := make([]listedID, 0, filter.Limit+1)
        ids := make([]int64, 0, filter.Limit+1)
        for rows.Next() {
                var item listedID
                if err := rows.Scan(&item.id, &item.amount, &item.updated, &item.num, &item.price); err != nil {
                        return domain.StarGiftResalePage{}, err
                }
                listed = append(listed, item)
                ids = append(ids, item.id)
        }
        if err := rows.Err(); err != nil {
                return domain.StarGiftResalePage{}, err
        }
        hasMore := len(listed) > filter.Limit
        if hasMore {
                listed, ids = listed[:filter.Limit], ids[:filter.Limit]
        }
        uniqueByID, err := NewStarGiftStore(s.db).UniqueByIDs(ctx, ids)
        if err != nil {
                return domain.StarGiftResalePage{}, err
        }
        page := domain.StarGiftResalePage{Count: total, Gifts: make([]domain.UniqueStarGift, 0, len(ids))}
        for _, item := range listed {
                gift, ok := uniqueByID[item.id]
                if !ok {
                        return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
                }
                page.Gifts = append(page.Gifts, gift)
        }
        if hasMore && len(listed) > 0 {
                last := listed[len(listed)-1]
                switch {
                case filter.SortByPrice:
                        page.NextOffset = fmt.Sprintf("p:%d:%d", last.price, last.id)
                case filter.SortByNum:
                        page.NextOffset = fmt.Sprintf("n:%d:%d", last.num, last.id)
                default:
                        page.NextOffset = fmt.Sprintf("d:%d:%d", last.updated, last.id)
                }
        }
        return page, nil
}

func (s *StarGiftLifecycleStore) UniqueStarGiftValueInfo(ctx context.Context, uniqueGiftID int64) (domain.StarGiftValueInfo, error) {
        var (
                out                  domain.StarGiftValueInfo
                giftDate             int
                giftStars            int64
                revisionUpgradeStars int64
                prepaidUpgradeStars  int64
                upgradeDate          pgtype.Timestamptz
                lastSaleCurrency     string
                lastSaleAmount       int64
                floorStars, floorTon int64
                sumStars, sumTon     int64
                cntStars, cntTon     int
                listedCount          int
        )
        err := s.db.QueryRow(ctx, `
SELECT sg.gift_date, cr.stars, COALESCE(ccr.upgrade_stars,0), COALESCE(sg.prepaid_upgrade_stars,0),
       u.created_at, u.last_sale_date, COALESCE(u.last_sale_currency,''), COALESCE(u.last_sale_amount,0),
       COALESCE((SELECT MIN(l.amount) FROM star_gift_listings l
                 JOIN unique_star_gifts lu ON lu.id=l.unique_gift_id
                 WHERE lu.gift_id=u.gift_id AND l.currency='XTR'), 0),
       COALESCE((SELECT MIN(l.amount) FROM star_gift_listings l
                 JOIN unique_star_gifts lu ON lu.id=l.unique_gift_id
                 WHERE lu.gift_id=u.gift_id AND l.currency='TON'), 0),
       COALESCE((SELECT SUM(sa.amount) FROM star_gift_sales sa
                 JOIN unique_star_gifts su ON su.id=sa.unique_gift_id
                 WHERE su.gift_id=u.gift_id AND sa.currency='XTR'), 0),
       (SELECT COUNT(*) FROM star_gift_sales sa
        JOIN unique_star_gifts su ON su.id=sa.unique_gift_id
        WHERE su.gift_id=u.gift_id AND sa.currency='XTR'),
       COALESCE((SELECT SUM(sa.amount) FROM star_gift_sales sa
                 JOIN unique_star_gifts su ON su.id=sa.unique_gift_id
                 WHERE su.gift_id=u.gift_id AND sa.currency='TON'), 0),
       (SELECT COUNT(*) FROM star_gift_sales sa
        JOIN unique_star_gifts su ON su.id=sa.unique_gift_id
        WHERE su.gift_id=u.gift_id AND sa.currency='TON'),
       (SELECT COUNT(*) FROM star_gift_listings l
        JOIN unique_star_gifts lu ON lu.id=l.unique_gift_id
        WHERE lu.gift_id=u.gift_id AND NOT lu.burned AND lu.owner_address='')
FROM unique_star_gifts u
JOIN peer_star_gifts sg ON sg.id=u.source_saved_gift_id
JOIN star_gift_catalog_revisions cr ON cr.id=sg.catalog_revision_id
LEFT JOIN star_gift_collectible_revisions ccr ON ccr.id=u.collectible_revision_id
WHERE u.id=$1`, uniqueGiftID).Scan(&giftDate, &giftStars, &revisionUpgradeStars, &prepaidUpgradeStars,
                &upgradeDate, &out.LastSaleDate, &lastSaleCurrency, &lastSaleAmount,
                &floorStars, &floorTon, &sumStars, &cntStars, &sumTon, &cntTon, &listedCount)
        if errors.Is(err, pgx.ErrNoRows) {
                return domain.StarGiftValueInfo{}, domain.ErrStarGiftNotFound
        }
        if err != nil {
                return domain.StarGiftValueInfo{}, fmt.Errorf("star gift value info: %w", err)
        }

        // Графа «Ценность» считается в TON (нанотоны): это валюта маркета этого
        // сервера, курс звёзды↔нанотоны задаётся оператором
        // (TELESRV_STARGIFT_RESELL_RATE_STARS / _NANOTON) и уже используется
        // листингами и оплатами рынка, поэтому все цены согласованы между собой.
        rate := domain.CurrentStarGiftExchangeRate()
        tonForStars := func(stars int64) int64 {
                if stars <= 0 {
                        return 0
                }
                return rate.TonForStars(stars)
        }
        tonAmount := func(currency string, amount int64) int64 {
                switch domain.StarGiftCurrency(currency) {
                case domain.StarGiftCurrencyTON:
                        return amount
                case domain.StarGiftCurrencyStars:
                        return tonForStars(amount)
                default:
                        return 0
                }
        }

        // Дата первой продажи — момент улучшения подарка до уникального
        // (создание строки unique_star_gifts); fallback — дата дарения.
        out.InitialSaleDate = giftDate
        if upgradeDate.Valid && !upgradeDate.Time.IsZero() {
                out.InitialSaleDate = int(upgradeDate.Time.Unix())
        }
        // Начальная цена в звёздах складывается из стоимости подарка и стоимости
        // улучшения: предоплаченное улучшение учитывается по фактически
        // захваченной сумме (saved gift), обычное — по прайсу ревизии каталога.
        upgradeStars := revisionUpgradeStars
        if prepaidUpgradeStars > 0 {
                upgradeStars = prepaidUpgradeStars
        }
        out.InitialSaleStars = giftStars + upgradeStars
        out.InitialSalePrice = tonForStars(out.InitialSaleStars)
        // Дата последней продажи появляется только после покупки на маркете
        // (unique_star_gifts.last_sale_* пишутся исключительно resale-покупкой).
        out.LastSalePrice = tonAmount(lastSaleCurrency, lastSaleAmount)

        // Минимальная цена — минимум среди активных листингов того же типа
        // подарка (звёздные листинги приводятся к нанотонам по курсу).
        if f := tonForStars(floorStars); f > 0 {
                out.FloorPrice = f
        }
        if floorTon > 0 && (out.FloorPrice == 0 || floorTon < out.FloorPrice) {
                out.FloorPrice = floorTon
        }
        // Средняя цена — среднее по истории продаж того же типа (обе валюты,
        // приведённые к нанотонам; TonForStars линеен по звёздам, поэтому
        // среднее суммы равно сумме средних).
        if n := cntStars + cntTon; n > 0 {
                out.AveragePrice = (tonForStars(sumStars) + sumTon) / int64(n)
        }

        // Оценка ценности: последняя продажа → средняя (флаг value_is_average) →
        // минимальная → начальная цена.
        out.Currency = "TON"
        if out.LastSalePrice > 0 {
                out.Value = out.LastSalePrice
        } else if out.AveragePrice > 0 {
                out.Value, out.ValueIsAverage = out.AveragePrice, true
        } else if out.FloorPrice > 0 {
                out.Value = out.FloorPrice
        } else {
                out.Value = out.InitialSalePrice
        }
        out.ListedCount = listedCount
        return out, nil
}

func (s *StarGiftLifecycleStore) SetStarGiftListing(ctx context.Context, req domain.StarGiftListingRequest) (domain.UniqueStarGift, error) {
        if req.ActorUserID <= 0 || !req.Ref.Valid() || req.Date <= 0 || req.Amount != nil && !req.Amount.Valid() {
                return domain.UniqueStarGift{}, domain.ErrStarGiftResaleUnavailable
        }
        // Раунд 20: серверные лимиты цены листинга (обе валюты), а не только
        // per-gift resell_min_stars из каталога.
        if req.Amount != nil {
                if err := s.classifyResalePrice(req.Amount.Currency, req.Amount.Amount); err != nil {
                        return domain.UniqueStarGift{}, err
                }
        }
        var uniqueID int64
        err := withTx(ctx, s.db, "set star gift listing", func(tx pgx.Tx) error {
                saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
                if err != nil {
                        return err
                }
                if !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.CanResellAt > req.Date || saved.Owner != req.Ref.Owner {
                        return domain.ErrStarGiftResaleUnavailable
                }
                if saved.Owner.Type == domain.PeerTypeUser && saved.Owner.ID != req.ActorUserID {
                        return domain.ErrStarGiftOwnerInvalid
                }
                unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, saved.UniqueGiftID)
                if err != nil {
                        return err
                }
                if !found || unique.Burned || unique.Owner != saved.Owner || unique.OwnerAddress != "" {
                        return domain.ErrStarGiftResaleUnavailable
                }
                uniqueID = unique.ID
                if req.Amount == nil {
                        if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, unique.ID); err != nil {
                                return err
                        }
                        // Раунд 43: снятие с продажи сбрасывает и resale_ton_only —
                        // флаг описывает АКТИВНЫЙ листинг «только за TON». Без сброса
                        // уникальный подарок навсегда оставался resale_ton_only=true
                        // без листинга (клиенты рисовали «оплату только в TON»),
                        // пока владелец не перевыпустит листинг в звёздах.
                        if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET resale_ton_only=false,updated_at=now() WHERE id=$1`, unique.ID); err != nil {
                                return err
                        }
                } else {
                        // catalog.resell_min_stars — ТОЛЬКО отображаемая метка «цены от N
                        // звёзд» для типа подарка (проекция MIN(star_gift_listings.amount),
                        // см. updateStarGiftResaleProjection); она НЕ ограничивает цену
                        // листинга. Единственный пол — серверный лимит из конфига
                        // (classifyResalePrice выше): ниже его листинг отклоняется как
                        // RESELL_STARS_TOO_FEW, а не STARGIFT_INVALID.
                        // Листинг в TON — «только TON» (resale_ton_only): покупатель платит
                        // нанотонами, сервер показывает эквивалент в звёздах. Листинг в
                        // звёздах принимает обе валюты: TON-цена считается сервером от курса.
                        _, err = tx.Exec(ctx, `INSERT INTO star_gift_listings(unique_gift_id,seller_peer_type,seller_peer_id,currency,amount,listed_at,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$6)
ON CONFLICT(unique_gift_id) DO UPDATE SET currency=EXCLUDED.currency,amount=EXCLUDED.amount,updated_at=EXCLUDED.updated_at,version=star_gift_listings.version+1`,
                                unique.ID, string(saved.Owner.Type), saved.Owner.ID, string(req.Amount.Currency), req.Amount.Amount, req.Date)
                        if err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET resale_ton_only=$2,updated_at=now() WHERE id=$1`,
                                unique.ID, req.Amount.Currency == domain.StarGiftCurrencyTON); err != nil {
                                return err
                        }
                }
                return updateStarGiftResaleProjection(ctx, tx, unique.GiftID)
        })
        if err != nil {
                return domain.UniqueStarGift{}, err
        }
        unique, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
        if err != nil {
                return domain.UniqueStarGift{}, err
        }
        if !found {
                return domain.UniqueStarGift{}, domain.ErrStarGiftNotFound
        }
        return unique, nil
}

func (s *StarGiftLifecycleStore) TransferStarGift(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error) {
        if s == nil || s.messages == nil || req.ActorUserID <= 0 || !req.Ref.Valid() || !validLifecyclePeer(req.To) ||
                req.To == req.Ref.Owner || req.ChargeStars < 0 || req.Date <= 0 || strings.TrimSpace(req.CommandKey) == "" {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
        }
        if req.To.Type != domain.PeerTypeUser {
                return s.transferStarGiftWithoutPrivateMessage(ctx, req)
        }
        // Передача подарка, принадлежащего каналу, отправляет сообщение получателю
        // от имени 777000 с from_id = канал (сервисный диалог, подпись
        // «{канал} передал(а) Вам подарок!»). Личная передача, как и раньше,
        // уходит от имени самого владельца без from_id в действии.
        fromChannel := req.Ref.Owner.Type == domain.PeerTypeChannel
        messageSenderID := req.ActorUserID
        if fromChannel {
                if err := ensureOfficialSystemUserWithDB(ctx, s.db, domain.Message{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: domain.OfficialSystemUserID}}); err != nil {
                        return domain.StarGiftTransferResult{}, err
                }
                messageSenderID = domain.OfficialSystemUserID
        }
        messageReq := domain.SendPrivateTextRequest{
                SenderUserID: messageSenderID, RecipientUserID: req.To.ID,
                RandomID: lifecycleCommandRandomID("gift-transfer", req.ActorUserID, req.CommandKey), Date: req.Date,
                OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.ActorUserID,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionStarGiftUnique, StarGiftUnique: &domain.MessageStarGiftUniqueAction{Transferred: true, Saved: true},
                }},
        }
        var result domain.StarGiftTransferResult
        var sourceSaved domain.SavedStarGift
        hooks := privateSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
                        saved, unique, err := lockTransferableStarGift(ctx, tx, req.ActorUserID, req.Ref, req.Date)
                        if err != nil {
                                return err
                        }
                        if saved.TransferStars != req.ChargeStars {
                                return domain.ErrStarGiftTransferUnavailable
                        }
                        if err := ensureNoStarGiftMarketConflict(ctx, tx, unique.ID); err != nil {
                                return err
                        }
                        balance, err := s.debitLifecycleAmount(ctx, tx, req.ActorUserID,
                                domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: req.ChargeStars},
                                domain.StarsReasonGiftTransfer, req.To, req.Date, "",
                                starsLedgerExtra{giftID: unique.ID, giftIsUnique: true})
                        if err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,updated_at=now() WHERE id=$1`,
                                unique.ID, string(req.To.Type), req.To.ID); err != nil {
                                return err
                        }
                        if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                                return err
                        }
                        sourceSaved = saved
                        unique.Owner = req.To
                        saved.Owner = req.To
                        result.Saved, result.Unique, result.Balance = saved, unique, balance
                        send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(unique, req.ActorUserID, transferActionSourceOwner(fromChannel, req.Ref.Owner), req.To, saved, req.RecipientUnsaved)
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
                        msgID := sent.RecipientMessage.ID
                        if messageSenderID == req.To.ID {
                                msgID = sent.SenderMessage.ID
                        }
                        if msgID <= 0 {
                                return domain.ErrStarGiftTransferUnavailable
                        }
                        if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='user',owner_peer_id=$2,from_user_id=$3,
                         msg_id=$4,saved_id=0,upgrade_msg_id=$4,gift_date=$5,name_hidden=false,unsaved=$6,pinned_order=0,
                         can_transfer_at=0 WHERE id=$1`, result.Saved.ID, req.To.ID, req.ActorUserID, msgID, req.Date, req.RecipientUnsaved); err != nil {
                                return err
                        }
                        if err := registerUserStarGiftMessageRef(ctx, tx, req.To.ID, msgID, result.Saved.ID, result.Unique.ID); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
                         from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
                         VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, req.ActorUserID, strings.TrimSpace(req.CommandKey), result.Unique.ID,
                                string(req.Ref.Owner.Type), req.Ref.Owner.ID, string(req.To.Type), req.To.ID, req.ChargeStars, result.Balance.Balance, req.Date); err != nil {
                                return err
                        }
                        result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = msgID, 0, msgID, req.Date
                        result.Saved.FromUserID = req.ActorUserID
                        result.Saved.Unsaved = req.RecipientUnsaved
                        if sourceSaved.Owner.Type == domain.PeerTypeUser {
                                _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date)
                                return err
                        }
                        return nil
                },
        }
        sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
        if err != nil {
                return domain.StarGiftTransferResult{}, err
        }
        result.Send, result.Duplicate = sent, sent.Duplicate
        if sent.Duplicate {
                return s.loadTransferReplay(ctx, req, sent)
        }
        if fromChannel {
                // Уведомление не влияет на исход передачи: агрегат уже зафиксирован,
                // поэтому сбой доставки сообщения владельцу не откатывает операцию.
                _ = s.notifyChannelGiftTransfer(ctx, req, result)
        }
        return result, nil
}

// transferActionSourceOwner возвращает исходного владельца подарка для
// проекции from_id: у канальных передач это канал (from_id = канал в
// приватном действии), у личных — пустой peer (from_id в приватных копиях
// отсутствует, актор берётся из messageService.from_id).
func transferActionSourceOwner(fromChannel bool, owner domain.Peer) domain.Peer {
        if fromChannel {
                return owner
        }
        return domain.Peer{}
}

// notifyChannelGiftTransfer рассылает создателю канала сервисное сообщение от
// имени 777000 о передаче подарка канала. Получатель-пользователь (в том числе
// сам создатель) уже получил личную копию и повторно не уведомляется.
func (s *StarGiftLifecycleStore) notifyChannelGiftTransfer(ctx context.Context, req domain.StarGiftTransferRequest, result domain.StarGiftTransferResult) error {
        if s == nil || s.messages == nil || result.Unique.ID <= 0 {
                return nil
        }
        var creatorID int64
        if err := s.db.QueryRow(ctx, `SELECT creator_user_id FROM channels WHERE id=$1 AND NOT deleted`,
                req.Ref.Owner.ID).Scan(&creatorID); err != nil {
                return err
        }
        if creatorID <= 0 || req.To.Type == domain.PeerTypeUser && req.To.ID == creatorID {
                return nil
        }
        action := transferUniqueAction(result.Unique, req.ActorUserID, req.Ref.Owner, req.To, result.Saved, false)
        if req.To.Type == domain.PeerTypeUser {
                // Копия владельца — подпись «{канал} передал(а) {получатель}
                // подарок!» (ActionUniqueGiftTransferService): peer должен указывать
                // на получателя, from_id — на канал. transferred=true запрещает
                // клиенту действия над чужим подарком на этой копии.
                action.Peer = req.To
                action.SavedID = 0
        }
        // Подпись копии владельца всегда строится от канала-источника:
        // from_id = канал и для пользовательского, и для канального получателя
        // («{канал} передал(а) {получатель} подарок!») — актор-админ в
        // сервисном сообщении не участвует.
        action.FromUserID = 0
        if req.Ref.Owner.Type == domain.PeerTypeChannel && req.Ref.Owner.ID != 0 {
                action.FromPeer = req.Ref.Owner
        }
        _, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:    domain.OfficialSystemUserID,
                RecipientUserID: creatorID,
                RandomID:        lifecycleCommandRandomID("channel-gift-transfer-notify", req.CommandKey, creatorID),
                Date:            req.Date,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionStarGiftUnique, StarGiftUnique: action,
                }},
        })
        return err
}

func (s *StarGiftLifecycleStore) PurchaseResaleStarGift(ctx context.Context, req domain.StarGiftResalePurchaseRequest) (domain.StarGiftTransferResult, error) {
        if s == nil || s.messages == nil || req.BuyerUserID <= 0 || strings.TrimSpace(req.Slug) == "" ||
                !validLifecyclePeer(req.To) || !req.Amount.Valid() || req.FormID == 0 ||
                strings.TrimSpace(req.CommandKey) == "" || req.Date <= 0 {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
        }
        unique, found, err := NewStarGiftStore(s.db).UniqueBySlug(ctx, req.Slug)
        if err != nil || !found {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
        }
        seller := unique.Owner
        var replayUniqueID, replayFromID, replayToID, replayAmount int64
        var replayFromType, replayToType, replayCurrency string
        replayErr := s.db.QueryRow(ctx, `SELECT t.unique_gift_id,t.from_peer_type,t.from_peer_id,t.to_peer_type,t.to_peer_id,
                s.currency,s.amount FROM star_gift_transfer_commands t
                JOIN star_gift_sales s ON s.command_key=t.command_key AND s.unique_gift_id=t.unique_gift_id
                WHERE t.actor_user_id=$1 AND t.command_key=$2`, req.BuyerUserID, strings.TrimSpace(req.CommandKey)).Scan(
                &replayUniqueID, &replayFromType, &replayFromID, &replayToType, &replayToID, &replayCurrency, &replayAmount)
        if replayErr == nil {
                if replayUniqueID != unique.ID || replayToType != string(req.To.Type) || replayToID != req.To.ID ||
                        replayCurrency != string(req.Amount.Currency) || replayAmount != req.Amount.Amount {
                        return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
                }
                seller = domain.Peer{Type: domain.PeerType(replayFromType), ID: replayFromID}
        } else if !errors.Is(replayErr, pgx.ErrNoRows) {
                return domain.StarGiftTransferResult{}, replayErr
        } else if !validLifecyclePeer(unique.Owner) || unique.Owner == req.To {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
        } else {
                // Вайтлист disallow_resell (раунд 20): покупать улучшенные экземпляры
                // на маркете могут только пользователи из allowed_buyers; остальным —
                // STARGIFT_RESELL_NOT_ALLOWED.
                whitelist, whitelistErr := NewStarGiftStore(s.db).GetWhitelistInfo(ctx, unique.GiftID, req.BuyerUserID)
                if whitelistErr != nil {
                        return domain.StarGiftTransferResult{}, whitelistErr
                }
                if whitelist.HasWhitelist && whitelist.DisallowResell && !whitelist.Allowed {
                        return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleNotAllowed
                }
        }
        // Раунд 24 (дамп 198247): покупка коллекционного подарка на маркете сразу
        // в канал — это «помещение подарка на канал». Ранее fork отправлял
        // покупателю само-сообщение (попадало в «Избранное»), а владелец/админы
        // канала не получали ничего. Официальный сервер шлёт сервисное сообщение
        // от имени «Telegram» (777000) владельцу/админам с правом постить.
        if req.To.Type == domain.PeerTypeChannel {
                return s.purchaseResaleStarGiftToChannel(ctx, req, seller)
        }
        // Сообщение о покупке с маркета отправляет ПОКУПАТЕЛЬ: официальные клиенты
        // показывают «You bought this gift for X» в out-боксе отправителя и
        // «{buyer} bought you a gift for X» в копии получателя подарка. Отправка
        // от продавца переворачивала роли в подписи (продавец «покупал» подарок).
        messageSenderID := req.BuyerUserID
        messageRecipientID := req.BuyerUserID
        if req.To.Type == domain.PeerTypeUser {
                messageRecipientID = req.To.ID
        }
        messageReq := domain.SendPrivateTextRequest{
                SenderUserID: messageSenderID, RecipientUserID: messageRecipientID,
                RandomID: lifecycleCommandRandomID("gift-resale", req.BuyerUserID, req.CommandKey), Date: req.Date,
                OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.BuyerUserID,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionStarGiftUnique, StarGiftUnique: &domain.MessageStarGiftUniqueAction{Transferred: true, Saved: true},
                }},
        }
        var result domain.StarGiftTransferResult
        var commissionAmount int64
        var resaleAmountField domain.StarGiftAmount
        var sourceSaved domain.SavedStarGift
        hooks := privateSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
                        var listingCurrency, sellerType string
                        var listingAmount, sellerID, uniqueID int64
                        if err := tx.QueryRow(ctx, `SELECT l.currency,l.amount,l.seller_peer_type,l.seller_peer_id,u.id
                         FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
                         WHERE lower(u.slug)=lower($1) FOR UPDATE OF l,u`, strings.TrimSpace(req.Slug)).Scan(
                                &listingCurrency, &listingAmount, &sellerType, &sellerID, &uniqueID); err != nil {
                                if errors.Is(err, pgx.ErrNoRows) {
                                        return domain.ErrStarGiftResaleUnavailable
                                }
                                return err
                        }
                        if sellerType != string(seller.Type) || sellerID != seller.ID ||
                                !resalePaymentMatchesListing(listingCurrency, listingAmount, req.Amount) {
                                return domain.ErrStarGiftResaleUnavailable
                        }
                        saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, uniqueID)
                        if err != nil || !found || !saved.LifecycleStatus.Live() || saved.Owner != seller {
                                return domain.ErrStarGiftResaleUnavailable
                        }
                        gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, uniqueID)
                        if err != nil || !found || gift.Burned || gift.Owner != saved.Owner {
                                return domain.ErrStarGiftResaleUnavailable
                        }
                        // require_premium на коллекционных подарках — только маркетинговый
                        // признак (наследуется от исходного для отображения на рынке),
                        // покупка разрешена независимо от наличия подписки.
                        // Проблема C: дебет покупателя и кредит продавца делят один
                        // публичный transaction_id — клиент показывает одну операцию.
                        pairedTransactionID := domain.NewStarsTransactionID(false)
                        balance, err := s.debitLifecycleAmount(ctx, tx, req.BuyerUserID, req.Amount, domain.StarsReasonGiftResale,
                                saved.Owner, req.Date, "",
                                starsLedgerExtra{giftID: uniqueID, giftIsUnique: true, transactionID: pairedTransactionID})
                        if err != nil {
                                return err
                        }
                        // Раунд 31: продавец получает валюту покупателя — звёздный
                        // листинг, оплаченный серверным TON-эквивалентом, начисляет
                        // продавцу TON, и наоборот; комиссия маркета считается от
                        // фактической оплаты внутри creditPeerLifecycleAmount.
                        proceeds := req.Amount
                        if _, commission, err := s.creditPeerLifecycleAmount(ctx, tx, seller, req.BuyerUserID, proceeds,
                                domain.StarsReasonGiftResale, domain.Peer{Type: domain.PeerTypeUser, ID: req.BuyerUserID},
                                gift.ID, req.Date, "", starsLedgerExtra{giftIsUnique: true, transactionID: pairedTransactionID}); err != nil {
                                return err
                        } else {
                                commissionAmount = commission
                        }
                        if err := s.refundPendingStarGiftOffers(ctx, tx, uniqueID, req.Date, "listing purchased"); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, uniqueID); err != nil {
                                return err
                        }
                        if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,
                         last_sale_date=$4,last_sale_currency=$5,last_sale_amount=$6,resale_ton_only=false,updated_at=now() WHERE id=$1`,
                                uniqueID, string(req.To.Type), req.To.ID, req.Date, listingCurrency, listingAmount); err != nil {
                                return err
                        }
                        gift.Owner = req.To
                        gift.ResellAmount = nil
                        // Раунд 43: листинг закрыт покупкой — «только TON» больше не
                        // описывает подарок; иначе флаг переезжает к новому владельцу
                        // вместе со снимком в transferUniqueAction.
                        gift.ResaleTonOnly = false
                        gift.LastSaleDate = req.Date
                        gift.LastSaleAmount = &domain.StarGiftAmount{Currency: req.Amount.Currency, Amount: req.Amount.Amount}
                        sourceSaved = saved
                        saved.Owner = req.To
                        if req.To.Type == domain.PeerTypeChannel {
                                saved.MsgID, saved.SavedID = 0, saved.ID
                        }
                        result.Saved, result.Unique, result.Balance = saved, gift, balance
                        send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(gift, messageSenderID, domain.Peer{}, req.To, saved, req.To.Type == domain.PeerTypeUser && req.RecipientUnsaved)
                        resaleAmount := req.Amount
                        send.Media.ServiceAction.StarGiftUnique.ResaleAmount = &resaleAmount
                        resaleAmountField = resaleAmount
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
                        msgID, savedID := sent.RecipientMessage.ID, int64(0)
                        if req.To.Type == domain.PeerTypeChannel {
                                msgID, savedID = 0, result.Saved.ID
                        }
                        if req.To.Type == domain.PeerTypeUser && msgID <= 0 {
                                // Покупка «себе» — само-сообщение: бокс получателя может быть
                                // пуст, владелец-бокс в этом случае отправительский.
                                msgID = sent.SenderMessage.ID
                        }
                        if req.To.Type == domain.PeerTypeUser && msgID <= 0 {
                                return domain.ErrStarGiftResaleUnavailable
                        }
                        if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,from_user_id=$4,
                         msg_id=$5,saved_id=$6,upgrade_msg_id=$5,gift_date=$7,name_hidden=false,unsaved=$8,pinned_order=0,can_transfer_at=0
                         WHERE id=$1`, result.Saved.ID, string(req.To.Type), req.To.ID, messageSenderID, msgID, savedID, req.Date,
                                req.To.Type == domain.PeerTypeUser && req.RecipientUnsaved); err != nil {
                                return err
                        }
                        result.Saved.Unsaved = req.To.Type == domain.PeerTypeUser && req.RecipientUnsaved
                        if req.To.Type == domain.PeerTypeUser {
                                if err := registerUserStarGiftMessageRef(ctx, tx, req.To.ID, msgID, result.Saved.ID, result.Unique.ID); err != nil {
                                        return err
                                }
                        } else {
                                notificationMessageID := sent.RecipientMessage.ID
                                if notificationMessageID <= 0 {
                                        return fmt.Errorf("channel resale notification missing buyer box")
                                }
                                if err := registerViewerStarGiftMessageRef(ctx, tx, req.BuyerUserID, notificationMessageID,
                                        result.Saved.ID, req.To, result.Unique.ID); err != nil {
                                        return err
                                }
                        }
                        if _, err := tx.Exec(ctx, `INSERT INTO star_gift_sales(unique_gift_id,seller_peer_type,seller_peer_id,
                         buyer_peer_type,buyer_peer_id,currency,amount,commission_amount,sold_at,command_key)
                         VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, result.Unique.ID, string(seller.Type), seller.ID,
                                string(req.To.Type), req.To.ID, string(req.Amount.Currency), req.Amount.Amount, commissionAmount,
                                req.Date, strings.TrimSpace(req.CommandKey)); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
                         from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
                         VALUES($1,$2,$3,$4,$5,$6,$7,0,$8,$9)`, req.BuyerUserID, strings.TrimSpace(req.CommandKey),
                                result.Unique.ID, string(seller.Type), seller.ID, string(req.To.Type), req.To.ID, result.Balance.Balance, req.Date); err != nil {
                                return err
                        }
                        if req.To.Type == domain.PeerTypeChannel {
                                action := domain.ChannelMessageAction{Type: domain.ChannelActionStarGiftUnique,
                                        StarGiftUnique: transferUniqueAction(result.Unique, messageSenderID, domain.Peer{}, req.To, result.Saved, false)}
                                if err := NewChannelStore(tx).appendStarGiftAdminLogTx(ctx, tx, req.To.ID, req.BuyerUserID,
                                        result.Saved.ID, req.Date, action); err != nil {
                                        return err
                                }
                        }
                        result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = msgID, savedID, msgID, req.Date
                        result.Saved.FromUserID = messageSenderID
                        // Раунд 23: восстановлена карточка продажи у продавца — регрессия
                        // маршрутизации «отправляет покупатель» (само-сообщение продавца
                        // «Вы продали этот подарок за X», официальная подпись
                        // ActionUniqueGiftResaleSoldOutbound). Вставка идёт в той же
                        // транзакции ДО retire старых карточек: порядок событий продавца
                        // [user_emoji_status, new_message, edit_message] зафиксирован
                        // интеграционным тестом.
                        if seller.Type == domain.PeerTypeUser {
                                saleCard := transferUniqueAction(result.Unique, messageSenderID, domain.Peer{}, req.To, result.Saved, false)
                                saleCard.ResaleAmount = &resaleAmountField
                                // Расписка о продаже не несёт живых capability-таймеров:
                                // подарок уже принадлежит покупателю.
                                saleCard.CanExportAt, saleCard.TransferStars = 0, 0
                                saleCard.CanTransferAt, saleCard.CanResellAt = 0, 0
                                saleCard.DropOriginalDetailsStars, saleCard.CanCraftAt = 0, 0
                                if _, err := insertStarGiftSellerSaleCardTx(ctx, tx, s.messages, seller.ID, saleCard, req.Date); err != nil {
                                        return err
                                }
                        }
                        if sourceSaved.Owner.Type == domain.PeerTypeUser {
                                if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date); err != nil {
                                        return err
                                }
                        }
                        return updateStarGiftResaleProjection(ctx, tx, result.Unique.GiftID)
                },
        }
        sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
        if err != nil {
                return domain.StarGiftTransferResult{}, err
        }
        result.Send, result.Duplicate = sent, sent.Duplicate
        if sent.Duplicate {
                return s.loadTransferReplay(ctx, domain.StarGiftTransferRequest{ActorUserID: req.BuyerUserID, CommandKey: req.CommandKey}, sent)
        }
        return result, nil
}

// purchaseResaleStarGiftToChannel — покупка коллекционного подарка на маркете
// сразу в канал (раунд 24, официальный дамп 198247). Подарок помещается на
// канал без приватного само-сообщения покупателю («Избранное»): владельцу и
// админам с правом постить уходит сервисное сообщение от «Telegram» (777000)
// с saved=true, from_id=покупателя (кто поместил), peer=канал, saved_id и
// окнами capability-таймеров; флаг transferred на уведомлении не ставится.
// Продавцу, как и в пользовательской ветке, уходит карточка продажи.
func (s *StarGiftLifecycleStore) purchaseResaleStarGiftToChannel(ctx context.Context, req domain.StarGiftResalePurchaseRequest, seller domain.Peer) (domain.StarGiftTransferResult, error) {
        // Идемпотентный реплей: команда пишется транзакционно, повторный запрос
        // возвращает сохранённый результат без списания и дублей уведомлений.
        var replayUniqueID, replayBalance int64
        replayErr := s.db.QueryRow(ctx, `SELECT unique_gift_id,balance_after FROM star_gift_transfer_commands
WHERE actor_user_id=$1 AND command_key=$2`, req.BuyerUserID, strings.TrimSpace(req.CommandKey)).
                Scan(&replayUniqueID, &replayBalance)
        if replayErr == nil {
                return s.loadTransferReplay(ctx, domain.StarGiftTransferRequest{ActorUserID: req.BuyerUserID, CommandKey: req.CommandKey},
                        domain.SendPrivateTextResult{})
        } else if !errors.Is(replayErr, pgx.ErrNoRows) {
                return domain.StarGiftTransferResult{}, replayErr
        }
        var result domain.StarGiftTransferResult
        err := withTx(ctx, s.db, "resale star gift to channel", func(tx pgx.Tx) error {
                var listingCurrency, sellerType string
                var listingAmount, sellerID, uniqueID int64
                if err := tx.QueryRow(ctx, `SELECT l.currency,l.amount,l.seller_peer_type,l.seller_peer_id,u.id
                 FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
                 WHERE lower(u.slug)=lower($1) FOR UPDATE OF l,u`, strings.TrimSpace(req.Slug)).Scan(
                        &listingCurrency, &listingAmount, &sellerType, &sellerID, &uniqueID); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.ErrStarGiftResaleUnavailable
                        }
                        return err
                }
                if sellerType != string(seller.Type) || sellerID != seller.ID ||
                        !resalePaymentMatchesListing(listingCurrency, listingAmount, req.Amount) {
                        return domain.ErrStarGiftResaleUnavailable
                }
                saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, uniqueID)
                if err != nil || !found || !saved.LifecycleStatus.Live() || saved.Owner != seller {
                        return domain.ErrStarGiftResaleUnavailable
                }
                gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, uniqueID)
                if err != nil || !found || gift.Burned || gift.Owner != saved.Owner {
                        return domain.ErrStarGiftResaleUnavailable
                }
                // require_premium на коллекционных подарках — маркетинговый признак,
                // покупка в канал разрешена независимо от подписки (как в user-ветке).
                // Проблема C: общий публичный transaction_id у дебета покупателя и
                // кредита продавца (см. PurchaseResaleStarGift).
                pairedTransactionID := domain.NewStarsTransactionID(false)
                balance, err := s.debitLifecycleAmount(ctx, tx, req.BuyerUserID, req.Amount, domain.StarsReasonGiftResale,
                        saved.Owner, req.Date, "",
                        starsLedgerExtra{giftID: uniqueID, giftIsUnique: true, transactionID: pairedTransactionID})
                if err != nil {
                        return err
                }
                var commissionAmount int64
                // Раунд 31: продавец получает валюту покупателя (см. PurchaseResaleStarGift).
                proceeds := req.Amount
                if _, commission, err := s.creditPeerLifecycleAmount(ctx, tx, seller, req.BuyerUserID, proceeds,
                        domain.StarsReasonGiftResale, domain.Peer{Type: domain.PeerTypeUser, ID: req.BuyerUserID},
                        gift.ID, req.Date, "", starsLedgerExtra{giftIsUnique: true, transactionID: pairedTransactionID}); err != nil {
                        return err
                } else {
                        commissionAmount = commission
                }
                if err := s.refundPendingStarGiftOffers(ctx, tx, uniqueID, req.Date, "listing purchased"); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, uniqueID); err != nil {
                        return err
                }
                if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,
                 last_sale_date=$4,last_sale_currency=$5,last_sale_amount=$6,resale_ton_only=false,updated_at=now() WHERE id=$1`,
                        uniqueID, string(req.To.Type), req.To.ID, req.Date, listingCurrency, listingAmount); err != nil {
                        return err
                }
                gift.Owner = req.To
                gift.ResellAmount = nil
                // Раунд 43: сброс «только TON» при покупке в канал — как в user-ветке.
                gift.ResaleTonOnly = false
                gift.LastSaleDate = req.Date
                gift.LastSaleAmount = &domain.StarGiftAmount{Currency: req.Amount.Currency, Amount: req.Amount.Amount}
                sourceSaved := saved
                saved.Owner = req.To
                saved.MsgID, saved.SavedID = 0, saved.ID
                if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='channel',owner_peer_id=$2,from_user_id=$3,
                 msg_id=0,saved_id=id,upgrade_msg_id=0,gift_date=$4,name_hidden=false,unsaved=false,pinned_order=0,can_transfer_at=0
                 WHERE id=$1`, saved.ID, req.To.ID, req.BuyerUserID, req.Date); err != nil {
                        return err
                }
                result.Saved, result.Unique, result.Balance = saved, gift, balance
                result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = 0, saved.ID, 0, req.Date
                result.Saved.FromUserID = req.BuyerUserID
                resaleAmount := req.Amount
                if _, err := tx.Exec(ctx, `INSERT INTO star_gift_sales(unique_gift_id,seller_peer_type,seller_peer_id,
                 buyer_peer_type,buyer_peer_id,currency,amount,commission_amount,sold_at,command_key)
                 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
                        result.Unique.ID, string(seller.Type), seller.ID, string(req.To.Type), req.To.ID,
                        string(req.Amount.Currency), req.Amount.Amount, commissionAmount, req.Date, strings.TrimSpace(req.CommandKey)); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
                 from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
                 VALUES($1,$2,$3,$4,$5,$6,$7,0,$8,$9)`, req.BuyerUserID, strings.TrimSpace(req.CommandKey),
                        result.Unique.ID, string(seller.Type), seller.ID, string(req.To.Type), req.To.ID, result.Balance.Balance, req.Date); err != nil {
                        return err
                }
                action := domain.ChannelMessageAction{Type: domain.ChannelActionStarGiftUnique,
                        StarGiftUnique: transferUniqueAction(result.Unique, req.BuyerUserID, domain.Peer{}, req.To, result.Saved, false)}
                if err := NewChannelStore(tx).appendStarGiftAdminLogTx(ctx, tx, req.To.ID, req.BuyerUserID,
                        result.Saved.ID, req.Date, action); err != nil {
                        return err
                }
                // Уведомление владельцу/админам от «Telegram» (777000) — тот же
                // механизм, что и у прямого переноса подарка на канал (раунд 23).
                notification := *action.StarGiftUnique
                notification.Transferred = false
                if err := enqueueChannelStarGiftUniqueNotifications(ctx, tx, result.Saved.ID, req.To.ID, req.Date,
                        channelStarGiftNotificationKindUnique, &notification, 0); err != nil {
                        return err
                }
                if seller.Type == domain.PeerTypeUser {
                        saleCard := transferUniqueAction(result.Unique, req.BuyerUserID, domain.Peer{}, req.To, result.Saved, false)
                        saleCard.ResaleAmount = &resaleAmount
                        // Расписка о продаже не несёт живых capability-таймеров:
                        // подарок уже принадлежит каналу.
                        saleCard.CanExportAt, saleCard.TransferStars = 0, 0
                        saleCard.CanTransferAt, saleCard.CanResellAt = 0, 0
                        saleCard.DropOriginalDetailsStars, saleCard.CanCraftAt = 0, 0
                        if _, err := insertStarGiftSellerSaleCardTx(ctx, tx, s.messages, seller.ID, saleCard, req.Date); err != nil {
                                return err
                        }
                }
                if sourceSaved.Owner.Type == domain.PeerTypeUser {
                        if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date); err != nil {
                                return err
                        }
                }
                return updateStarGiftResaleProjection(ctx, tx, result.Unique.GiftID)
        })
        if err == nil && result.Saved.ID > 0 {
                // Рассылка после коммита — идемпотентна и переживает рестарт.
                _, _ = s.dispatchChannelStarGiftNotifications(ctx, req.Date, maxChannelStarGiftNotificationRecipients, result.Saved.ID)
        }
        return result, err
}

func lockSavedStarGiftByUniqueID(ctx context.Context, tx pgx.Tx, uniqueID int64) (domain.SavedStarGift, bool, error) {
        row := tx.QueryRow(ctx, `SELECT p.id,p.owner_peer_type,p.owner_peer_id,p.from_user_id,p.gift_id,p.catalog_revision_id,
         p.msg_id,p.saved_id,p.gift_date,p.name_hidden,p.unsaved,p.converted,p.convert_stars,p.prepaid_upgrade_stars,p.prepaid_upgrade_hash,p.gift_num,COALESCE(p.paid_stars, 0),
         p.lifecycle_status,p.transfer_stars,p.can_export_at,p.can_transfer_at,p.can_resell_at,p.drop_original_details_stars,p.can_craft_at,
         p.message,COALESCE(p.message_entities,'[]'::jsonb)::text,COALESCE(p.unique_gift_id,0),p.upgrade_msg_id,p.pinned_order,
         COALESCE((SELECT array_agg(i.collection_id ORDER BY c.sort_order,i.collection_id) FROM star_gift_collection_items i
         JOIN star_gift_collections c ON c.collection_id=i.collection_id WHERE i.saved_gift_id=p.id),ARRAY[]::integer[]),COALESCE(p.refunded, false)
         FROM peer_star_gifts p WHERE p.unique_gift_id=$1 FOR UPDATE`, uniqueID)
        saved, err := scanSavedStarGift(row)
        if errors.Is(err, pgx.ErrNoRows) {
                return domain.SavedStarGift{}, false, nil
        }
        return saved, err == nil, err
}

func (s *StarGiftLifecycleStore) refundPendingStarGiftOffers(ctx context.Context, tx pgx.Tx, uniqueID int64, date int, reason string) error {
        rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,currency,amount,owner_peer_type,owner_peer_id
         FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending' FOR UPDATE`, uniqueID)
        if err != nil {
                return err
        }
        type pending struct {
                id, buyer, amount, ownerID int64
                currency, ownerType        string
        }
        items := make([]pending, 0)
        for rows.Next() {
                var item pending
                if err := rows.Scan(&item.id, &item.buyer, &item.currency, &item.amount, &item.ownerType, &item.ownerID); err != nil {
                        rows.Close()
                        return err
                }
                items = append(items, item)
        }
        rows.Close()
        for _, item := range items {
                if err := s.creditLifecycleAmount(ctx, tx, item.buyer, domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount},
                        domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerType(item.ownerType), ID: item.ownerID}, date, "",
                        starsLedgerExtra{giftID: uniqueID, giftIsUnique: true, refunded: true}); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='cancelled',resolved_at=$2 WHERE id=$1`, item.id, date); err != nil {
                        return err
                }
        }
        _ = reason
        return nil
}

func (s *StarGiftLifecycleStore) SendStarGiftOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error) {
        if s == nil || s.messages == nil || req.BuyerUserID <= 0 || req.Owner.Type != domain.PeerTypeUser ||
                req.Owner.ID <= 0 || req.Owner.ID == req.BuyerUserID || strings.TrimSpace(req.Slug) == "" ||
                !req.Price.Valid() || !validStarGiftOfferDuration(req.Duration) || req.RandomID == 0 || req.Date <= 0 {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
                return domain.StarGiftOfferResult{}, err
        }
        unique, found, err := NewStarGiftStore(s.db).UniqueBySlug(ctx, req.Slug)
        if err != nil || !found || unique.Owner != req.Owner || unique.Burned || unique.OwnerAddress != "" || unique.OfferMinStars <= 0 {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        messageReq := domain.SendPrivateTextRequest{
                SenderUserID: req.BuyerUserID, RecipientUserID: req.Owner.ID, RandomID: req.RandomID, Date: req.Date,
                OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.BuyerUserID,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                        Kind: domain.MessageServiceActionStarGiftOffer, StarGiftOffer: &domain.MessageStarGiftOfferAction{
                                Gift: unique, Price: req.Price, ExpiresAt: req.Date + req.Duration,
                        },
                }},
        }
        var result domain.StarGiftOfferResult
        hooks := privateSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
                        // Serialize a new pending offer with Craft/transfer/export, all of
                        // which close market claims before changing the gift lifecycle.
                        if _, err := tx.Exec(ctx, `SELECT id FROM unique_star_gifts WHERE id=$1 FOR UPDATE`, unique.ID); err != nil {
                                return err
                        }
                        gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, unique.ID)
                        if err != nil || !found || gift.Owner != req.Owner || gift.Burned || gift.OwnerAddress != "" || gift.OfferMinStars <= 0 {
                                return domain.ErrStarGiftOfferInvalid
                        }
                        // Вайтлист disallow_resell (раунд 20): делать офферы на этот
                        // подарок могут только пользователи из allowed_buyers; остальным —
                        // STARGIFT_OFFER_NOT_ALLOWED. Выставлять на продажу и
                        // разрешать/отклонять офферы на свои подарки это не ограничивает.
                        whitelist, whitelistErr := NewStarGiftStore(tx).GetWhitelistInfo(ctx, gift.GiftID, req.BuyerUserID)
                        if whitelistErr != nil {
                                return whitelistErr
                        }
                        if whitelist.HasWhitelist && whitelist.DisallowResell && !whitelist.Allowed {
                                return domain.ErrStarGiftOfferNotAllowed
                        }
                        // Раунд 21: лимит на минимальную цену предложения снят — покупатель
                        // может предложить любую положительную сумму в любой валюте.
                        // offer_min_stars больше не является нижней границей цены оффера;
                        // требование «цена положительна» покрывает req.Price.Valid() выше.
                        // Лимиты цены оффера (раунд 21): для предложений сделки действует
                        // только верхняя граница (stars_max/ton_max) — нижняя граница
                        // маркета на офферы не распространяется.
                        if err := s.classifyResalePriceMax(req.Price.Currency, req.Price.Amount); err != nil {
                                return err
                        }
                        balance, err := s.debitLifecycleAmount(ctx, tx, req.BuyerUserID, req.Price, domain.StarsReasonGiftOffer,
                                req.Owner, req.Date, "",
                                starsLedgerExtra{giftID: gift.ID, giftIsUnique: true})
                        if err != nil {
                                return err
                        }
                        var offerID int64
                        if err := tx.QueryRow(ctx, `INSERT INTO star_gift_offers(buyer_user_id,owner_peer_type,owner_peer_id,
                         unique_gift_id,currency,amount,random_id,created_at,expires_at,balance_after)
                         VALUES($1,'user',$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, req.BuyerUserID, req.Owner.ID,
                                gift.ID, string(req.Price.Currency), req.Price.Amount, req.RandomID, req.Date, req.Date+req.Duration, balance.Balance).Scan(&offerID); err != nil {
                                return err
                        }
                        result.Offer = domain.StarGiftOffer{ID: offerID, BuyerUserID: req.BuyerUserID, Owner: req.Owner,
                                UniqueGiftID: gift.ID, Price: req.Price, RandomID: req.RandomID, Status: "pending",
                                CreatedAt: req.Date, ExpiresAt: req.Date + req.Duration, Gift: gift}
                        result.Balance = balance
                        send.Media.ServiceAction.StarGiftOffer.Gift = gift
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
                        ownerMsgID := sent.RecipientMessage.ID
                        buyerMsgID := sent.SenderMessage.ID
                        if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET offer_msg_id=$2,buyer_msg_id=$3 WHERE id=$1`, result.Offer.ID, ownerMsgID, buyerMsgID); err != nil {
                                return err
                        }
                        result.Offer.OfferMsgID, result.Offer.BuyerMsgID = ownerMsgID, buyerMsgID
                        return nil
                },
        }
        sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
        if err != nil {
                return domain.StarGiftOfferResult{}, err
        }
        result.Send, result.Duplicate = sent, sent.Duplicate
        if sent.Duplicate {
                return s.loadOfferByBuyerRandom(ctx, req.BuyerUserID, req.RandomID, sent)
        }
        return result, nil
}

func validStarGiftOfferDuration(duration int) bool {
        switch duration {
        case 120, 21600, 43200, 86400, 129600, 172800, 259200:
                return true
        default:
                return false
        }
}

func (s *StarGiftLifecycleStore) loadOfferByBuyerRandom(ctx context.Context, buyerUserID, randomID int64, sent domain.SendPrivateTextResult) (domain.StarGiftOfferResult, error) {
        offer, err := scanStarGiftOffer(s.db.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
         currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
         FROM star_gift_offers WHERE buyer_user_id=$1 AND random_id=$2`, buyerUserID, randomID))
        if err != nil {
                return domain.StarGiftOfferResult{}, err
        }
        gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, offer.UniqueGiftID)
        if err != nil || !found {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        offer.Gift = gift
        var balance int64
        if offer.Price.Currency == domain.StarGiftCurrencyTON {
                _ = s.db.QueryRow(ctx, `SELECT balance_nanoton FROM ton_balances WHERE user_id=$1`, buyerUserID).Scan(&balance)
        } else {
                _ = s.db.QueryRow(ctx, `SELECT balance FROM stars_balances WHERE user_id=$1`, buyerUserID).Scan(&balance)
        }
        return domain.StarGiftOfferResult{Offer: offer, Balance: domain.StarsBalance{UserID: buyerUserID, Balance: balance}, Send: sent, Duplicate: true}, nil
}

func scanStarGiftOffer(row rowScanner) (domain.StarGiftOffer, error) {
        var offer domain.StarGiftOffer
        var ownerType, currency string
        if err := row.Scan(&offer.ID, &offer.BuyerUserID, &ownerType, &offer.Owner.ID, &offer.UniqueGiftID,
                &currency, &offer.Price.Amount, &offer.RandomID, &offer.OfferMsgID, &offer.BuyerMsgID,
                &offer.Status, &offer.CreatedAt, &offer.ExpiresAt, &offer.ResolvedAt, new(int64)); err != nil {
                return domain.StarGiftOffer{}, err
        }
        offer.Owner.Type = domain.PeerType(ownerType)
        offer.Price.Currency = domain.StarGiftCurrency(currency)
        return offer, nil
}

func (s *StarGiftLifecycleStore) ResolveStarGiftOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error) {
        if s == nil || s.messages == nil || req.OwnerUserID <= 0 || req.OfferMsgID <= 0 || req.Date <= 0 {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
                return domain.StarGiftOfferResult{}, err
        }
        offer, err := scanStarGiftOffer(s.db.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
         currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
         FROM star_gift_offers WHERE owner_peer_type='user' AND owner_peer_id=$1 AND offer_msg_id=$2`, req.OwnerUserID, req.OfferMsgID))
        if err != nil || offer.Status != "pending" || offer.ExpiresAt <= req.Date {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferExpired
        }
        gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, offer.UniqueGiftID)
        if err != nil || !found {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        offer.Gift = gift
        actionKind := domain.MessageServiceActionStarGiftUnique
        action := &domain.MessageServiceAction{Kind: actionKind, StarGiftUnique: &domain.MessageStarGiftUniqueAction{
                Gift: gift, FromUserID: req.OwnerUserID,
                Transferred: true, FromOffer: true, Saved: true,
        }}
        if req.Decline {
                action = &domain.MessageServiceAction{Kind: domain.MessageServiceActionStarGiftOfferDeclined,
                        StarGiftOfferDeclined: &domain.MessageStarGiftOfferDeclinedAction{Gift: gift, Price: offer.Price}}
        }
        messageReq := domain.SendPrivateTextRequest{SenderUserID: req.OwnerUserID, RecipientUserID: offer.BuyerUserID,
                RandomID: lifecycleCommandRandomID("resolve-offer", offer.ID, req.Decline), Date: req.Date,
                OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.OwnerUserID,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: action}}
        var result domain.StarGiftOfferResult
        var commissionAmount int64
        var sourceSaved domain.SavedStarGift
        hooks := privateSendTxHooks{
                before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
                        locked, err := scanStarGiftOffer(tx.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
                         currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
                         FROM star_gift_offers WHERE id=$1 FOR UPDATE`, offer.ID))
                        if err != nil || locked.Status != "pending" || locked.ExpiresAt <= req.Date {
                                return domain.ErrStarGiftOfferExpired
                        }
                        locked.Gift = gift
                        if req.Decline {
                                if err := s.creditLifecycleAmount(ctx, tx, locked.BuyerUserID, locked.Price, domain.StarsReasonGiftOffer,
                                        locked.Owner, req.Date, "",
                                        starsLedgerExtra{giftID: locked.UniqueGiftID, giftIsUnique: true, refunded: true}); err != nil {
                                        return err
                                }
                                if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='declined',resolved_at=$2,resolution_notified=true WHERE id=$1`, locked.ID, req.Date); err != nil {
                                        return err
                                }
                                // Раунд 20: исходное сервисное сообщение-оффер перестает показывать
                                // обратный отсчет — обе проекции получают Declined (кнопки у
                                // продавца исчезают, покупатель видит «предложение отклонено»).
                                if err := s.editStarGiftOfferMessageStateTx(ctx, tx, req.OwnerUserID, req.OfferMsgID, false, true, req.Date); err != nil {
                                        return err
                                }
                                locked.Status, locked.ResolvedAt = "declined", req.Date
                                result.Offer = locked
                                return nil
                        }
                        saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, locked.UniqueGiftID)
                        if err != nil || !found || saved.Owner != locked.Owner || !saved.LifecycleStatus.Live() {
                                return domain.ErrStarGiftOfferInvalid
                        }
                        current, found, err := NewStarGiftStore(tx).UniqueByID(ctx, locked.UniqueGiftID)
                        if err != nil || !found || current.Owner != locked.Owner || current.Burned || current.OwnerAddress != "" {
                                return domain.ErrStarGiftOfferInvalid
                        }
                        if _, commission, err := s.creditPeerLifecycleAmount(ctx, tx, locked.Owner, req.OwnerUserID, locked.Price,
                                domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID},
                                current.ID, req.Date, "", starsLedgerExtra{giftIsUnique: true}); err != nil {
                                return err
                        } else {
                                commissionAmount = commission
                        }
                        if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, current.ID); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type='user',owner_peer_id=$2,
                         last_sale_date=$3,last_sale_currency=$4,last_sale_amount=$5,updated_at=now() WHERE id=$1`, current.ID,
                                locked.BuyerUserID, req.Date, string(locked.Price.Currency), locked.Price.Amount); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='accepted',resolved_at=$2,resolution_notified=true WHERE id=$1`, locked.ID, req.Date); err != nil {
                                return err
                        }
                        // Раунд 20: исходное сообщение принятого оффера получает Accepted;
                        // офферы того же подарка, автоматически отмененные этой покупкой,
                        // получают Declined — их кнопки у продавца тоже пропадают.
                        if err := s.editStarGiftOfferMessageStateTx(ctx, tx, req.OwnerUserID, req.OfferMsgID, true, false, req.Date); err != nil {
                                return err
                        }
                        superseded, err := s.refundPendingStarGiftOffersExcept(ctx, tx, current.ID, locked.ID, req.Date)
                        if err != nil {
                                return err
                        }
                        for _, cancelled := range superseded {
                                if err := s.editStarGiftOfferMessageStateTx(ctx, tx, cancelled.ownerID, cancelled.offerMsgID, false, true, req.Date); err != nil {
                                        return err
                                }
                        }
                        current.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID}
                        current.ResellAmount = nil
                        current.LastSaleDate = req.Date
                        current.LastSaleAmount = &locked.Price
                        locked.Status, locked.ResolvedAt, locked.Gift = "accepted", req.Date, current
                        sourceSaved = saved
                        saved.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID}
                        result.Offer = locked
                        result.Unique = current
                        result.Saved = saved
                        send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(current, req.OwnerUserID, domain.Peer{}, saved.Owner, saved,
                                saved.Owner.Type == domain.PeerTypeUser && req.RecipientUnsavedFor != nil && req.RecipientUnsavedFor(locked.BuyerUserID))
                        send.Media.ServiceAction.StarGiftUnique.FromOffer = true
                        resaleAmount := locked.Price
                        send.Media.ServiceAction.StarGiftUnique.ResaleAmount = &resaleAmount
                        return nil
                },
                after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
                        if req.Decline {
                                return nil
                        }
                        msgID := sent.RecipientMessage.ID
                        if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='user',owner_peer_id=$2,from_user_id=$3,
                         msg_id=$4,saved_id=0,upgrade_msg_id=$4,gift_date=$5,name_hidden=false,unsaved=false,pinned_order=0,can_transfer_at=0
                         WHERE id=$1`, result.Saved.ID, result.Offer.BuyerUserID, req.OwnerUserID, msgID, req.Date); err != nil {
                                return err
                        }
                        if err := registerUserStarGiftMessageRef(ctx, tx, result.Offer.BuyerUserID, msgID,
                                result.Saved.ID, result.Unique.ID); err != nil {
                                return err
                        }
                        result.Saved.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: result.Offer.BuyerUserID}
                        result.Saved.FromUserID, result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = req.OwnerUserID, msgID, 0, msgID, req.Date
                        if _, err := tx.Exec(ctx, `INSERT INTO star_gift_sales(unique_gift_id,seller_peer_type,seller_peer_id,
                         buyer_peer_type,buyer_peer_id,currency,amount,commission_amount,sold_at,command_key)
                         VALUES($1,'user',$2,'user',$3,$4,$5,$6,$7,$8)`, result.Offer.UniqueGiftID, req.OwnerUserID,
                                result.Offer.BuyerUserID, string(result.Offer.Price.Currency), result.Offer.Price.Amount, commissionAmount,
                                req.Date, fmt.Sprintf("offer:%d", result.Offer.ID)); err != nil {
                                return err
                        }
                        if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date); err != nil {
                                return err
                        }
                        return updateStarGiftResaleProjection(ctx, tx, result.Offer.Gift.GiftID)
                },
        }
        sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
        if err != nil {
                return domain.StarGiftOfferResult{}, err
        }
        if sent.Duplicate {
                reloaded, loadErr := s.loadOfferByBuyerRandom(ctx, offer.BuyerUserID, offer.RandomID, sent)
                if loadErr != nil {
                        return domain.StarGiftOfferResult{}, loadErr
                }
                reloaded.Duplicate = true
                return reloaded, nil
        }
        result.Send = sent
        return result, nil
}

func (s *StarGiftLifecycleStore) expireStarGiftOffers(ctx context.Context, now int) error {
        if now <= 0 || s.messages == nil {
                return nil
        }
        if _, err := s.expireStarGiftOffersBatch(ctx, now, 100); err != nil {
                return err
        }
        _, err := s.dispatchStarGiftOfferResolutions(ctx, 100)
        return err
}

func (s *StarGiftLifecycleStore) expireStarGiftOffersBatch(ctx context.Context, now, limit int) (int, error) {
        if now <= 0 || limit <= 0 {
                return 0, nil
        }
        processed := 0
        err := withTx(ctx, s.db, "expire star gift offers", func(tx pgx.Tx) error {
                rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,currency,amount
FROM star_gift_offers WHERE status='pending' AND expires_at<=$1 ORDER BY expires_at,id LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
                if err != nil {
                        return err
                }
                type expired struct {
                        id, buyer, ownerID, uniqueID, amount int64
                        ownerType, currency                  string
                }
                items := make([]expired, 0)
                for rows.Next() {
                        var item expired
                        if err := rows.Scan(&item.id, &item.buyer, &item.ownerType, &item.ownerID, &item.uniqueID, &item.currency, &item.amount); err != nil {
                                rows.Close()
                                return err
                        }
                        items = append(items, item)
                }
                if err := rows.Err(); err != nil {
                        rows.Close()
                        return err
                }
                rows.Close()
                for _, item := range items {
                        owner := domain.Peer{Type: domain.PeerType(item.ownerType), ID: item.ownerID}
                        if err := s.creditLifecycleAmount(ctx, tx, item.buyer,
                                domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount},
                                domain.StarsReasonGiftOffer, owner, now, "",
                                starsLedgerExtra{giftID: item.uniqueID, giftIsUnique: true, refunded: true}); err != nil {
                                return err
                        }
                        if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='expired',resolved_at=$2 WHERE id=$1`, item.id, now); err != nil {
                                return err
                        }
                }
                processed = len(items)
                return nil
        })
        return processed, err
}

func (s *StarGiftLifecycleStore) dispatchStarGiftOfferResolutions(ctx context.Context, limit int) (int, error) {
        if limit <= 0 || s.messages == nil {
                return 0, nil
        }
        rows, err := s.db.Query(ctx, `SELECT id,buyer_user_id,owner_peer_id,unique_gift_id,currency,amount,resolved_at,status
FROM star_gift_offers WHERE status IN ('expired','cancelled') AND NOT resolution_notified ORDER BY id LIMIT $1`, limit)
        if err != nil {
                return 0, err
        }
        type notice struct {
                id, buyer, owner, uniqueID, amount int64
                currency, status                   string
                date                               int
        }
        items := make([]notice, 0)
        for rows.Next() {
                var item notice
                if err := rows.Scan(&item.id, &item.buyer, &item.owner, &item.uniqueID, &item.currency, &item.amount, &item.date, &item.status); err != nil {
                        rows.Close()
                        return 0, err
                }
                items = append(items, item)
        }
        if err := rows.Err(); err != nil {
                rows.Close()
                return 0, err
        }
        rows.Close()
        for _, item := range items {
                gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, item.uniqueID)
                if err != nil || !found {
                        return 0, domain.ErrStarGiftOfferInvalid
                }
                _, err = s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{SenderUserID: item.owner, RecipientUserID: item.buyer,
                        RandomID: lifecycleCommandRandomID("resolve-offer-outbox", item.id, item.status), Date: item.date,
                        Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                                Kind: domain.MessageServiceActionStarGiftOfferDeclined, StarGiftOfferDeclined: &domain.MessageStarGiftOfferDeclinedAction{
                                        Gift: gift, Price: domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount}, Expired: item.status == "expired"}}}})
                if err != nil {
                        return 0, err
                }
                if _, err := s.db.Exec(ctx, `UPDATE star_gift_offers SET resolution_notified=true WHERE id=$1 AND status=$2`, item.id, item.status); err != nil {
                        return 0, err
                }
        }
        return len(items), nil
}

// starGiftCancelledOfferRef — ссылка на исходное сообщение отменённого оффера
// (проекция продавца), чтобы пометить его Declined в той же транзакции.
type starGiftCancelledOfferRef struct {
        ownerID    int64
        offerMsgID int
}

func (s *StarGiftLifecycleStore) refundPendingStarGiftOffersExcept(ctx context.Context, tx pgx.Tx, uniqueID, exceptID int64, date int) ([]starGiftCancelledOfferRef, error) {
        rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,currency,amount,owner_peer_type,owner_peer_id,offer_msg_id
         FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending' AND id<>$2 FOR UPDATE`, uniqueID, exceptID)
        if err != nil {
                return nil, err
        }
        type item struct {
                id, buyer, amount, ownerID int64
                currency, ownerType        string
                offerMsgID                 int
        }
        items := make([]item, 0)
        for rows.Next() {
                var v item
                if err := rows.Scan(&v.id, &v.buyer, &v.currency, &v.amount, &v.ownerType, &v.ownerID, &v.offerMsgID); err != nil {
                        rows.Close()
                        return nil, err
                }
                items = append(items, v)
        }
        if err := rows.Err(); err != nil {
                rows.Close()
                return nil, err
        }
        rows.Close()
        cancelled := make([]starGiftCancelledOfferRef, 0, len(items))
        for _, v := range items {
                if err := s.creditLifecycleAmount(ctx, tx, v.buyer, domain.StarGiftAmount{Currency: domain.StarGiftCurrency(v.currency), Amount: v.amount},
                        domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerType(v.ownerType), ID: v.ownerID}, date, "",
                        starsLedgerExtra{giftID: uniqueID, giftIsUnique: true, refunded: true}); err != nil {
                        return nil, err
                }
                if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='cancelled',resolved_at=$2 WHERE id=$1`, v.id, date); err != nil {
                        return nil, err
                }
                if v.offerMsgID > 0 {
                        cancelled = append(cancelled, starGiftCancelledOfferRef{ownerID: v.ownerID, offerMsgID: v.offerMsgID})
                }
        }
        return cancelled, nil
}

func (s *StarGiftLifecycleStore) transferStarGiftWithoutPrivateMessage(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error) {
        var result domain.StarGiftTransferResult
        err := withTx(ctx, s.db, "transfer star gift to channel", func(tx pgx.Tx) error {
                saved, unique, err := lockTransferableStarGift(ctx, tx, req.ActorUserID, req.Ref, req.Date)
                if err != nil {
                        return err
                }
                if saved.TransferStars != req.ChargeStars {
                        return domain.ErrStarGiftTransferUnavailable
                }
                if err := ensureNoStarGiftMarketConflict(ctx, tx, unique.ID); err != nil {
                        return err
                }
                balance, err := s.debitLifecycleAmount(ctx, tx, req.ActorUserID,
                        domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: req.ChargeStars},
                        domain.StarsReasonGiftTransfer, req.To, req.Date, "",
                        starsLedgerExtra{giftID: unique.ID, giftIsUnique: true})
                if err != nil {
                        return err
                }
                if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                        return err
                }
                sourceSaved := saved
                if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type='channel',owner_peer_id=$2,updated_at=now() WHERE id=$1`, unique.ID, req.To.ID); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='channel',owner_peer_id=$2,from_user_id=$3,
                 msg_id=0,saved_id=id,upgrade_msg_id=0,gift_date=$4,name_hidden=false,unsaved=false,pinned_order=0,can_transfer_at=0 WHERE id=$1`,
                        saved.ID, req.To.ID, req.ActorUserID, req.Date); err != nil {
                        return err
                }
                unique.Owner = req.To
                saved.Owner, saved.MsgID, saved.SavedID, saved.UpgradeMsgID, saved.Date = req.To, 0, saved.ID, 0, req.Date
                saved.FromUserID = req.ActorUserID
                // Раунд 25: передача С канала на другой канал — from_id действия
                // = канал-источник («{канал} передал(а) {канал-получатель} подарок!»),
                // выполнявший передачу аккаунт владельца в подписи не участвует.
                transfer := transferUniqueAction(unique, req.ActorUserID,
                        transferActionSourceOwner(sourceSaved.Owner.Type == domain.PeerTypeChannel, sourceSaved.Owner), req.To, saved, false)
                action := domain.ChannelMessageAction{Type: domain.ChannelActionStarGiftUnique,
                        StarGiftUnique: transfer}
                if err := NewChannelStore(tx).appendStarGiftAdminLogTx(ctx, tx, req.To.ID, req.ActorUserID, saved.ID, req.Date, action); err != nil {
                        return err
                }
                // Раунд 23 (дамп 198247): владелец/админы канала получают сервисное
                // уведомление «Telegram» о том, что уникальный подарок помещён на
                // канал. Официальная копия несёт saved=true, from_id=передающего,
                // peer=канал, saved_id и окно capability-таймеров; флаг transferred
                // на ней НЕ выставлен (это перенос на профиль канала, а не смена
                // владельца между пользователями).
                notification := *transfer
                notification.Transferred = false
                if err := enqueueChannelStarGiftUniqueNotifications(ctx, tx, saved.ID, req.To.ID, req.Date,
                        channelStarGiftNotificationKindUnique, &notification, 0); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
                 from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
                 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, req.ActorUserID, strings.TrimSpace(req.CommandKey), unique.ID,
                        string(req.Ref.Owner.Type), req.Ref.Owner.ID, string(req.To.Type), req.To.ID, req.ChargeStars, balance.Balance, req.Date); err != nil {
                        return err
                }
                result.Saved, result.Unique, result.Balance = saved, unique, balance
                if sourceSaved.Owner.Type == domain.PeerTypeUser {
                        if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, unique, req.Date); err != nil {
                                return err
                        }
                }
                return nil
        })
        if err != nil {
                return domain.StarGiftTransferResult{}, err
        }
        if result.Saved.ID > 0 {
                // Рассылка после коммита — идемпотентна и переживает рестарт.
                _, _ = s.dispatchChannelStarGiftNotifications(ctx, req.Date, maxChannelStarGiftNotificationRecipients, result.Saved.ID)
        }
        // Передача канальному получателю тоже уведомляет создателя
        // канала-отправителя: «{канал} передал(а) {канал-получатель} подарок!».
        if req.Ref.Owner.Type == domain.PeerTypeChannel {
                _ = s.notifyChannelGiftTransfer(ctx, req, result)
        }
        return result, nil
}

func lockTransferableStarGift(ctx context.Context, tx pgx.Tx, actorUserID int64, ref domain.SavedStarGiftRef, now int) (domain.SavedStarGift, domain.UniqueStarGift, error) {
        saved, unique, err := lockOwnedUniqueStarGift(ctx, tx, actorUserID, ref)
        if err != nil || saved.CanTransferAt > now {
                return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
        }
        return saved, unique, nil
}

// lockOwnedUniqueStarGift locks the live ownership aggregate without applying a
// transfer cooldown. Independent capabilities such as dropping original details
// must not be accidentally blocked by can_transfer_at.
func lockOwnedUniqueStarGift(ctx context.Context, tx pgx.Tx, actorUserID int64, ref domain.SavedStarGiftRef) (domain.SavedStarGift, domain.UniqueStarGift, error) {
        saved, err := lockSavedStarGiftForUpgrade(ctx, tx, ref)
        if err != nil {
                return domain.SavedStarGift{}, domain.UniqueStarGift{}, err
        }
        if !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.Owner != ref.Owner ||
                saved.Owner.Type == domain.PeerTypeUser && saved.Owner.ID != actorUserID {
                return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
        }
        unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, saved.UniqueGiftID)
        if err != nil {
                return domain.SavedStarGift{}, domain.UniqueStarGift{}, err
        }
        if !found || unique.Burned || unique.OwnerAddress != "" || unique.Owner != saved.Owner {
                return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
        }
        return saved, unique, nil
}

func ensureNoStarGiftMarketConflict(ctx context.Context, tx pgx.Tx, uniqueID int64) error {
        var listing, offers bool
        if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM star_gift_listings WHERE unique_gift_id=$1),
         EXISTS(SELECT 1 FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending')`, uniqueID).Scan(&listing, &offers); err != nil {
                return err
        }
        if listing || offers {
                return domain.ErrStarGiftTransferUnavailable
        }
        return nil
}

// transferUniqueAction строит messageActionStarGiftUnique передачи/покупки.
// recipientUnsaved — агрегатный флаг «не отображать в профиле получателя»:
// раунд 45 вычисляет его из настроек конфиденциальности получателя
// (privacyKeyStarGiftsAutoSave + исключения), и флаг saved сообщения обязан
// повторять его — строка «скрыт/показан в профиле» в сервисном сообщении
// следует приватности получателя, как и сетка профиля. Канальные получатели
// всегда Saved=true (правило auto-save приватности действует на личные
// профили).
func transferUniqueAction(unique domain.UniqueStarGift, fromUserID int64, from domain.Peer, to domain.Peer, saved domain.SavedStarGift, recipientUnsaved bool) *domain.MessageStarGiftUniqueAction {
        peer := to
        savedID := saved.SavedID
        canCraftAt := saved.CanCraftAt
        fromPeer := domain.Peer{}
        savedFlag := true
        if to.Type == domain.PeerTypeUser {
                // peer and saved_id are a shared channel-only TL flag. A user-owned
                // transferred gift is managed by this action message's id.
                peer = domain.Peer{}
                savedID = 0
                savedFlag = !recipientUnsaved
                // from_id у приватных копий личной передачи должен отсутствовать:
                // клиенты берут актора из messageService.from_id, иначе подписи
                // строятся от неверной стороны («продавец купил вам подарок» вместо
                // «вы купили подарок»). Поле сохраняется только для канальных
                // admin-log действий. Исключение — передача от канала: сообщение
                // уходит от 777000, и from_id = канал даёт подпись
                // «{канал} передал(а) Вам подарок!».
                fromUserID = 0
                if from.Type == domain.PeerTypeChannel && from.ID != 0 {
                        fromPeer = from
                }
        } else {
                // Preserve the durable entitlement for a future transfer back to a user,
                // but keep channel Craft hidden until its write/update path exists.
                canCraftAt = 0
                // Раунд 25: при передаче с канала на канал уведомление владельцу
                // канала-получателя уходит от 777000, и подпись «{канал-источник}
                // передал(а) {канал-получатель} подарок!» требует from_peer =
                // канал-источник — иначе копия канала показывает действие без
                // отправителя (интеграционный тест round25, шаг 4).
                if from.Type == domain.PeerTypeChannel && from.ID != 0 {
                        fromPeer = from
                }
        }
        return &domain.MessageStarGiftUniqueAction{Gift: unique, FromUserID: fromUserID, FromPeer: fromPeer, Peer: peer,
                SavedID: savedID, Transferred: true, Saved: savedFlag, CanExportAt: saved.CanExportAt,
                TransferStars: saved.TransferStars, CanTransferAt: saved.CanTransferAt, CanResellAt: saved.CanResellAt,
                DropOriginalDetailsStars: saved.DropOriginalDetailsStars, CanCraftAt: canCraftAt}
}

// starsLedgerExtra 携带礼物流水行的官方投影属性（礼物载荷与退款标志）。
// 变参可选：未指定时行为与历史版本完全一致。
type starsLedgerExtra struct {
        giftID       int64
        giftIsUnique bool
        refunded     bool
        // transactionID — явный публичный идентификатор для парных переводов
        // «аккаунт -> аккаунт» (проблема C): дебет и кредит делят один ID.
        transactionID string
}

func (s *StarGiftLifecycleStore) debitLifecycleAmount(ctx context.Context, tx pgx.Tx, userID int64, amount domain.StarGiftAmount,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title string, extra ...starsLedgerExtra) (domain.StarsBalance, error) {
        flags := domain.StarsLedgerFlags{}
        if len(extra) > 0 {
                flags.GiftID, flags.GiftIsUnique, flags.Refunded = extra[0].giftID, extra[0].giftIsUnique, extra[0].refunded
                flags.TransactionID = extra[0].transactionID
        }
        if amount.Amount == 0 {
                var balance domain.StarsBalance
                balance.UserID = userID
                err := tx.QueryRow(ctx, `SELECT balance,granted FROM stars_balances WHERE user_id=$1`, userID).Scan(&balance.Balance, &balance.Granted)
                if errors.Is(err, pgx.ErrNoRows) {
                        return balance, nil
                }
                return balance, err
        }
        if amount.Currency == domain.StarGiftCurrencyTON {
                if _, err := s.ensureTonGrantTx(ctx, tx, userID, date); err != nil {
                        return domain.StarsBalance{}, err
                }
                var balance int64
                if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton-$2,updated_at=now()
                 WHERE user_id=$1 AND balance_nanoton>=$2 RETURNING balance_nanoton`, userID, amount.Amount).Scan(&balance); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.StarsBalance{}, domain.ErrStarsInsufficient
                        }
                        return domain.StarsBalance{}, err
                }
                if err := insertTonTxnFull(ctx, tx, userID, -amount.Amount, reason, peer, date, flags); err != nil {
                        return domain.StarsBalance{}, err
                }
                return domain.StarsBalance{UserID: userID, Balance: balance}, nil
        }
        result := domain.StarsBalance{UserID: userID}
        var current int64
        if err := tx.QueryRow(ctx, `SELECT balance,granted FROM stars_balances WHERE user_id=$1 FOR UPDATE`, userID).Scan(&current, &result.Granted); err != nil {
                if errors.Is(err, pgx.ErrNoRows) {
                        return domain.StarsBalance{}, domain.ErrStarsInsufficient
                }
                return domain.StarsBalance{}, err
        }
        if current < amount.Amount {
                return domain.StarsBalance{}, domain.ErrStarsInsufficient
        }
        if err := tx.QueryRow(ctx, `UPDATE stars_balances SET balance=balance-$2,updated_at=now() WHERE user_id=$1 RETURNING balance`, userID, amount.Amount).Scan(&result.Balance); err != nil {
                return domain.StarsBalance{}, err
        }
        if _, err := insertStarsTxnFull(ctx, tx, userID, -amount.Amount, reason, peer, date, title, "", flags); err != nil {
                return domain.StarsBalance{}, err
        }
        return result, nil
}

func (s *StarGiftLifecycleStore) creditLifecycleAmount(ctx context.Context, tx pgx.Tx, userID int64, amount domain.StarGiftAmount,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title string, extra ...starsLedgerExtra) error {
        flags := domain.StarsLedgerFlags{}
        if len(extra) > 0 {
                flags.GiftID, flags.GiftIsUnique, flags.Refunded = extra[0].giftID, extra[0].giftIsUnique, extra[0].refunded
                flags.TransactionID = extra[0].transactionID
        }
        if amount.Currency == domain.StarGiftCurrencyTON {
                if _, err := tx.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,$2,false)
                 ON CONFLICT(user_id) DO UPDATE SET balance_nanoton=ton_balances.balance_nanoton+EXCLUDED.balance_nanoton,updated_at=now()`, userID, amount.Amount); err != nil {
                        return err
                }
                return insertTonTxnFull(ctx, tx, userID, amount.Amount, reason, peer, date, flags)
        }
        if _, err := tx.Exec(ctx, `INSERT INTO stars_balances(user_id,balance,updated_at) VALUES($1,$2,now())
         ON CONFLICT(user_id) DO UPDATE SET balance=stars_balances.balance+EXCLUDED.balance,updated_at=now()`, userID, amount.Amount); err != nil {
                return err
        }
        _, err := insertStarsTxnFull(ctx, tx, userID, amount.Amount, reason, peer, date, title, "", flags)
        return err
}

// insertTonTxnFull 写一条用户 TON 流水，含公开交易 ID 与官方投影属性。
func insertTonTxnFull(ctx context.Context, tx pgx.Tx, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, flags domain.StarsLedgerFlags) error {
        var giftID any
        if flags.GiftID > 0 {
                giftID = flags.GiftID
        }
        transactionID := flags.TransactionID
        if transactionID == "" {
                transactionID = domain.NewStarsTransactionID(true)
        }
        _, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,peer_type,peer_id,date,
        transaction_id,refunded,gift_id,gift_is_unique)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, userID, amount, string(reason), nullableStarGiftPeerType(peer),
                nullableStarGiftPeerID(peer), date, transactionID, flags.Refunded, giftID, flags.GiftIsUnique)
        return err
}

// creditPeerLifecycleAmount credits marketplace proceeds to the actual gift
// owner. Channel Stars and TON are isolated local revenue ledgers; neither is
// redirected to the administrator who happened to execute the RPC.
func (s *StarGiftLifecycleStore) creditPeerLifecycleAmount(ctx context.Context, tx pgx.Tx, owner domain.Peer,
        actorUserID int64, amount domain.StarGiftAmount, reason domain.StarsTransactionReason, counterparty domain.Peer,
        giftID int64, date int, title string, extra ...starsLedgerExtra) (int64, int64, error) {
        if !validLifecyclePeer(owner) || actorUserID <= 0 || !amount.Valid() || giftID <= 0 || date <= 0 {
                return 0, 0, domain.ErrStarGiftResaleUnavailable
        }
        flags := domain.StarsLedgerFlags{GiftID: giftID}
        if len(extra) > 0 {
                flags.GiftIsUnique, flags.Refunded = extra[0].giftIsUnique, extra[0].refunded
                flags.TransactionID = extra[0].transactionID
        }
        permille := s.market.StarsProceedsPermille
        if amount.Currency == domain.StarGiftCurrencyTON {
                permille = s.market.TONProceedsPermille
        }
        proceeds := amount.Amount/1000*int64(permille) + amount.Amount%1000*int64(permille)/1000
        commission := amount.Amount - proceeds
        credited := amount
        credited.Amount = proceeds
        if owner.Type == domain.PeerTypeUser {
                if proceeds > 0 {
                        if err := s.creditLifecycleAmount(ctx, tx, owner.ID, credited, reason, counterparty, date, title,
                                starsLedgerExtra{giftID: giftID, giftIsUnique: flags.GiftIsUnique, refunded: flags.Refunded,
                                        transactionID: flags.TransactionID}); err != nil {
                                return 0, 0, err
                        }
                }
                var balance int64
                if amount.Currency == domain.StarGiftCurrencyTON {
                        if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM ton_balances WHERE user_id=$1),0)`, owner.ID).Scan(&balance); err != nil {
                                return 0, 0, err
                        }
                } else if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM stars_balances WHERE user_id=$1),0)`, owner.ID).Scan(&balance); err != nil {
                        return 0, 0, err
                }
                return balance, commission, nil
        }

        var balance int64
        if amount.Currency == domain.StarGiftCurrencyTON {
                if proceeds == 0 {
                        err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM channel_ton_balances WHERE channel_id=$1),0)`, owner.ID).Scan(&balance)
                        return balance, commission, err
                }
                if err := tx.QueryRow(ctx, `INSERT INTO channel_ton_balances(channel_id,balance_nanoton) VALUES($1,$2)
                        ON CONFLICT(channel_id) DO UPDATE SET balance_nanoton=channel_ton_balances.balance_nanoton+EXCLUDED.balance_nanoton,updated_at=now()
                        RETURNING balance_nanoton`, owner.ID, proceeds).Scan(&balance); err != nil {
                        return 0, 0, err
                }
                channelTransactionID := flags.TransactionID
                if channelTransactionID == "" {
                        channelTransactionID = domain.NewStarsTransactionID(true)
                }
                if _, err := tx.Exec(ctx, `INSERT INTO channel_ton_transactions
                        (channel_id,actor_user_id,amount_nanoton,reason,peer_type,peer_id,gift_id,date,transaction_id,refunded,gift_is_unique)
                        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, owner.ID, actorUserID, proceeds, string(reason),
                        string(counterparty.Type), counterparty.ID, giftID, date, channelTransactionID,
                        flags.Refunded, flags.GiftIsUnique); err != nil {
                        return 0, 0, err
                }
                return balance, commission, nil
        }
        if proceeds == 0 {
                err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, owner.ID).Scan(&balance)
                return balance, commission, err
        }
        if err := tx.QueryRow(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,$2)
                ON CONFLICT(channel_id) DO UPDATE SET balance=channel_stars_balances.balance+EXCLUDED.balance,updated_at=now()
                RETURNING balance`, owner.ID, proceeds).Scan(&balance); err != nil {
                return 0, 0, err
        }
        channelTransactionID := flags.TransactionID
        if channelTransactionID == "" {
                channelTransactionID = domain.NewStarsTransactionID(false)
        }
        if _, err := tx.Exec(ctx, `INSERT INTO channel_stars_transactions
                (channel_id,actor_user_id,amount,reason,peer_type,peer_id,gift_id,date,transaction_id,refunded,gift_is_unique)
                VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, owner.ID, actorUserID, proceeds, string(reason),
                string(counterparty.Type), counterparty.ID, giftID, date, channelTransactionID,
                flags.Refunded, flags.GiftIsUnique); err != nil {
                return 0, 0, err
        }
        return balance, commission, nil
}

func (s *StarGiftLifecycleStore) loadTransferReplay(ctx context.Context, req domain.StarGiftTransferRequest, sent domain.SendPrivateTextResult) (domain.StarGiftTransferResult, error) {
        var uniqueID, balance int64
        if err := s.db.QueryRow(ctx, `SELECT unique_gift_id,balance_after FROM star_gift_transfer_commands WHERE actor_user_id=$1 AND command_key=$2`,
                req.ActorUserID, strings.TrimSpace(req.CommandKey)).Scan(&uniqueID, &balance); err != nil {
                return domain.StarGiftTransferResult{}, err
        }
        unique, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
        if err != nil || !found {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
        }
        saved, found, err := savedStarGiftByUniqueID(ctx, s.db, uniqueID)
        if err != nil || !found {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
        }
        uniqueCopy := unique
        saved.Unique = &uniqueCopy
        return domain.StarGiftTransferResult{Saved: saved, Unique: unique, Balance: domain.StarsBalance{UserID: req.ActorUserID, Balance: balance}, Send: sent, Duplicate: true}, nil
}

func savedStarGiftByUniqueID(ctx context.Context, db sqlcgen.DBTX, uniqueID int64) (domain.SavedStarGift, bool, error) {
        row := db.QueryRow(ctx, `SELECT p.id,p.owner_peer_type,p.owner_peer_id,p.from_user_id,p.gift_id,p.catalog_revision_id,
         p.msg_id,p.saved_id,p.gift_date,p.name_hidden,p.unsaved,p.converted,p.convert_stars,p.prepaid_upgrade_stars,p.prepaid_upgrade_hash,p.gift_num,COALESCE(p.paid_stars, 0),
         p.lifecycle_status,p.transfer_stars,p.can_export_at,p.can_transfer_at,p.can_resell_at,p.drop_original_details_stars,p.can_craft_at,
         p.message,COALESCE(p.message_entities,'[]'::jsonb)::text,COALESCE(p.unique_gift_id,0),p.upgrade_msg_id,p.pinned_order,
         COALESCE((SELECT array_agg(i.collection_id ORDER BY c.sort_order,i.collection_id) FROM star_gift_collection_items i
         JOIN star_gift_collections c ON c.collection_id=i.collection_id WHERE i.saved_gift_id=p.id),ARRAY[]::integer[]),COALESCE(p.refunded, false)
         FROM peer_star_gifts p WHERE p.unique_gift_id=$1`, uniqueID)
        saved, err := scanSavedStarGift(row)
        if errors.Is(err, pgx.ErrNoRows) {
                return domain.SavedStarGift{}, false, nil
        }
        return saved, err == nil, err
}

func updateStarGiftResaleProjection(ctx context.Context, tx pgx.Tx, giftID int64) error {
        // Раунд 28: счётчик «N for sale» на странице подарка обязан совпадать с
        // count'ом экрана маркета (ListResaleStarGifts) — тот же набор условий
        // (NOT u.burned AND u.owner_address=''). Без фильтров сгоревшие и
        // экспортированные экземпляры с осиротевшими листингами раздували
        // каталоговый счётчик: клиент показывал одно число, а на маркете было
        // другое (расхождение счётчиков «70 -> 55»).
        _, err := tx.Exec(ctx, `UPDATE star_gift_catalog c SET
 availability_resale=(SELECT COUNT(*) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
                     WHERE u.gift_id=c.gift_id AND NOT u.burned AND u.owner_address=''),
 resell_min_stars=COALESCE((SELECT MIN(l.amount) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
                     WHERE u.gift_id=c.gift_id AND l.currency='XTR' AND NOT u.burned AND u.owner_address=''),0),
 updated_at=now() WHERE c.gift_id=$1`, giftID)
        return err
}

func (s *StarGiftLifecycleStore) SetStarGiftNotifications(ctx context.Context, userID, channelID int64, enabled bool) error {
        if userID <= 0 || channelID <= 0 {
                return domain.ErrStarGiftOwnerInvalid
        }
        _, err := s.db.Exec(ctx, `INSERT INTO star_gift_notification_settings(user_id,channel_id,enabled) VALUES($1,$2,$3)
ON CONFLICT(user_id,channel_id) DO UPDATE SET enabled=EXCLUDED.enabled,updated_at=now()`, userID, channelID, enabled)
        return err
}

func (s *StarGiftLifecycleStore) StarGiftNotificationsEnabled(ctx context.Context, userID, channelID int64) (bool, error) {
        if s == nil || s.db == nil || userID <= 0 || channelID <= 0 {
                return false, domain.ErrStarGiftOwnerInvalid
        }
        var enabled bool
        err := s.db.QueryRow(ctx, `SELECT COALESCE((
SELECT enabled FROM star_gift_notification_settings
WHERE user_id=$1 AND channel_id=$2
),TRUE)`, userID, channelID).Scan(&enabled)
        return enabled, err
}

func (s *StarGiftLifecycleStore) RecordStarGiftWithdrawal(ctx context.Context, req domain.StarGiftWithdrawalRequest, provider, providerRequestID, url string, expiresAt int) (domain.StarGiftWithdrawal, error) {
        if req.UserID <= 0 || !req.Ref.Valid() || req.Date <= 0 || expiresAt <= req.Date || strings.TrimSpace(provider) == "" || strings.TrimSpace(providerRequestID) == "" || strings.TrimSpace(url) == "" {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        err := withTx(ctx, s.db, "record star gift withdrawal", func(tx pgx.Tx) error {
                saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
                if err != nil {
                        return err
                }
                if saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: req.UserID}) || !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.CanExportAt > req.Date {
                        return domain.ErrStarGiftTransferUnavailable
                }
                var existingID int64
                var existingStatus string
                var existingExpires int
                err = tx.QueryRow(ctx, `SELECT id,status,expires_at FROM star_gift_withdrawal_requests WHERE unique_gift_id=$1 FOR UPDATE`, saved.UniqueGiftID).
                        Scan(&existingID, &existingStatus, &existingExpires)
                if err != nil && !errors.Is(err, pgx.ErrNoRows) {
                        return err
                }
                if err == nil {
                        if existingStatus == "completed" || existingStatus == "pending" && existingExpires > req.Date {
                                return nil
                        }
                        _, err = tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET provider=$2,provider_request_id=$3,url=$4,
status='pending',created_at=$5,expires_at=$6,completed_at=0 WHERE id=$1`, existingID, provider, providerRequestID, url, req.Date, expiresAt)
                        return err
                }
                _, err = tx.Exec(ctx, `INSERT INTO star_gift_withdrawal_requests(unique_gift_id,owner_user_id,provider,provider_request_id,url,created_at,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7)`, saved.UniqueGiftID, req.UserID, provider, providerRequestID, url, req.Date, expiresAt)
                return err
        })
        if err != nil {
                return domain.StarGiftWithdrawal{}, err
        }
        // If an unexpired request already existed, return it instead of exposing a
        // newly generated but unpersisted bearer URL.
        saved, found, err := NewStarGiftStore(s.db).GetByRef(ctx, req.Ref)
        if err != nil || !found {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        return s.resolveStarGiftWithdrawalByUniqueID(ctx, saved.UniqueGiftID)
}

func (s *StarGiftLifecycleStore) ResolveStarGiftWithdrawal(ctx context.Context, providerRequestID string) (domain.StarGiftWithdrawal, bool, error) {
        providerRequestID = strings.TrimSpace(providerRequestID)
        if providerRequestID == "" || len(providerRequestID) > 256 {
                return domain.StarGiftWithdrawal{}, false, nil
        }
        var uniqueID int64
        if err := s.db.QueryRow(ctx, `SELECT unique_gift_id FROM star_gift_withdrawal_requests WHERE provider_request_id=$1`, providerRequestID).Scan(&uniqueID); err != nil {
                if errors.Is(err, pgx.ErrNoRows) {
                        return domain.StarGiftWithdrawal{}, false, nil
                }
                return domain.StarGiftWithdrawal{}, false, err
        }
        withdrawal, err := s.resolveStarGiftWithdrawalByUniqueID(ctx, uniqueID)
        return withdrawal, err == nil, err
}

func (s *StarGiftLifecycleStore) resolveStarGiftWithdrawalByUniqueID(ctx context.Context, uniqueID int64) (domain.StarGiftWithdrawal, error) {
        var out domain.StarGiftWithdrawal
        if err := s.db.QueryRow(ctx, `SELECT provider_request_id,url,expires_at,status FROM star_gift_withdrawal_requests WHERE unique_gift_id=$1`, uniqueID).
                Scan(&out.ProviderRequestID, &out.URL, &out.ExpiresAt, &out.Status); err != nil {
                return domain.StarGiftWithdrawal{}, err
        }
        gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
        if err != nil || !found {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        out.Gift = gift
        return out, nil
}

func (s *StarGiftLifecycleStore) CompleteStarGiftWithdrawal(ctx context.Context, providerRequestID string, date int) (domain.StarGiftWithdrawal, error) {
        providerRequestID = strings.TrimSpace(providerRequestID)
        if providerRequestID == "" || len(providerRequestID) > 256 || date <= 0 {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        expired := false
        err := withTx(ctx, s.db, "complete star gift withdrawal", func(tx pgx.Tx) error {
                var uniqueID, ownerUserID int64
                var status string
                var expiresAt int
                if err := tx.QueryRow(ctx, `SELECT unique_gift_id,owner_user_id,status,expires_at FROM star_gift_withdrawal_requests
WHERE provider_request_id=$1 FOR UPDATE`, providerRequestID).Scan(&uniqueID, &ownerUserID, &status, &expiresAt); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.ErrStarGiftWithdrawalUnavailable
                        }
                        return err
                }
                if status == "completed" {
                        return nil
                }
                if status != "pending" || expiresAt <= date {
                        expired = true
                        _, err := tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET status='failed',completed_at=$2 WHERE provider_request_id=$1`, providerRequestID, date)
                        return err
                }
                saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, uniqueID)
                if err != nil || !found || saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: ownerUserID}) || !saved.LifecycleStatus.Live() {
                        return domain.ErrStarGiftWithdrawalUnavailable
                }
                unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, uniqueID)
                if err != nil || !found || unique.Owner != saved.Owner || unique.Burned || unique.OwnerAddress != "" {
                        return domain.ErrStarGiftWithdrawalUnavailable
                }
                if err := s.refundPendingStarGiftOffers(ctx, tx, uniqueID, date, "gift exported"); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, uniqueID); err != nil {
                        return err
                }
                if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
                        return err
                }
                ownerAddress := "telesrv-owner:" + providerRequestID
                requestHash := sha256.Sum256([]byte(providerRequestID))
                giftAddress := fmt.Sprintf("telesrv-gift:%s:%x", unique.Slug, requestHash[:8])
                if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=NULL,owner_peer_id=NULL,
owner_address=$2,gift_address=$3,craft_chance_permille=0,updated_at=now() WHERE id=$1`, uniqueID, ownerAddress, giftAddress); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET lifecycle_status='exported',unsaved=true,pinned_order=0,can_craft_at=0 WHERE id=$1`, saved.ID); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET status='completed',completed_at=$2 WHERE provider_request_id=$1`, providerRequestID, date); err != nil {
                        return err
                }
                unique.Owner = domain.Peer{}
                unique.OwnerAddress = ownerAddress
                unique.GiftAddress = giftAddress
                unique.CraftChancePermille = 0
                if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, saved, unique, date); err != nil {
                        return err
                }
                return updateStarGiftResaleProjection(ctx, tx, unique.GiftID)
        })
        if err != nil {
                return domain.StarGiftWithdrawal{}, err
        }
        if expired {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        withdrawal, found, err := s.ResolveStarGiftWithdrawal(ctx, providerRequestID)
        if err != nil || !found {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        return withdrawal, nil
}

func (s *StarGiftLifecycleStore) TonBalance(ctx context.Context, userID int64) (int64, error) {
        if userID <= 0 {
                return 0, domain.ErrStarGiftOwnerInvalid
        }
        var balance int64
        err := withTx(ctx, s.db, "ensure internal ton grant", func(tx pgx.Tx) error {
                var err error
                balance, err = s.ensureTonGrantTx(ctx, tx, userID, int(time.Now().Unix()))
                return err
        })
        return balance, err
}

// TonTotalReceived — «Всего поступлений» TON (раунд 47, статистика пополнения
// баланса): сумма кредитных проводок личного TON-леджера (amount_nanoton>0)
// за всё время, без вычета списаний.
func (s *StarGiftLifecycleStore) TonTotalReceived(ctx context.Context, userID int64) (int64, error) {
        if s == nil || s.db == nil || userID <= 0 {
                return 0, nil
        }
        var total int64
        if err := s.db.QueryRow(ctx, `SELECT COALESCE(SUM(amount_nanoton),0) FROM ton_transactions WHERE user_id=$1 AND amount_nanoton > 0`, userID).
                Scan(&total); err != nil {
                return 0, fmt.Errorf("sum ton received: %w", err)
        }
        return total, nil
}

// TonReceivedDaily — дневные суммы кредитных проводок личного TON-леджера
// (раунд 48, график статистики баланса). Семантика совпадает с
// StarsStore.ReceivedDaily: Day — UTC-нулевой unix-день, Amount —
// amount_nanoton за день; дни без поступлений отсутствуют.
func (s *StarGiftLifecycleStore) TonReceivedDaily(ctx context.Context, userID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.db == nil || userID <= 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `
SELECT (date - (date % 86400)) AS day, SUM(amount_nanoton)
FROM ton_transactions WHERE user_id=$1 AND amount_nanoton > 0
GROUP BY 1 ORDER BY 1`, userID)
        if err != nil {
                return nil, fmt.Errorf("sum ton received daily: %w", err)
        }
        defer rows.Close()
        out := make([]domain.StarsDailyPoint, 0, 8)
        for rows.Next() {
                var point domain.StarsDailyPoint
                if err := rows.Scan(&point.Day, &point.Amount); err != nil {
                        return nil, fmt.Errorf("scan ton received daily: %w", err)
                }
                out = append(out, point)
        }
        return out, rows.Err()
}

// ChannelStarsReceivedDaily — дневные суммы кредитных проводок канального
// Stars-леджера (раунд 48, график статистики баланса канала).
func (s *StarGiftLifecycleStore) ChannelStarsReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.db == nil || channelID <= 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `
SELECT (date - (date % 86400)) AS day, SUM(amount)
FROM channel_stars_transactions WHERE channel_id=$1 AND amount > 0
GROUP BY 1 ORDER BY 1`, channelID)
        if err != nil {
                return nil, fmt.Errorf("sum channel stars received daily: %w", err)
        }
        defer rows.Close()
        out := make([]domain.StarsDailyPoint, 0, 8)
        for rows.Next() {
                var point domain.StarsDailyPoint
                if err := rows.Scan(&point.Day, &point.Amount); err != nil {
                        return nil, fmt.Errorf("scan channel stars received daily: %w", err)
                }
                out = append(out, point)
        }
        return out, rows.Err()
}

// ChannelTonReceivedDaily — дневные суммы кредитных проводок канального
// TON-леджера (раунд 48, график статистики баланса канала).
func (s *StarGiftLifecycleStore) ChannelTonReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.db == nil || channelID <= 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `
SELECT (date - (date % 86400)) AS day, SUM(amount_nanoton)
FROM channel_ton_transactions WHERE channel_id=$1 AND amount_nanoton > 0
GROUP BY 1 ORDER BY 1`, channelID)
        if err != nil {
                return nil, fmt.Errorf("sum channel ton received daily: %w", err)
        }
        defer rows.Close()
        out := make([]domain.StarsDailyPoint, 0, 8)
        for rows.Next() {
                var point domain.StarsDailyPoint
                if err := rows.Scan(&point.Day, &point.Amount); err != nil {
                        return nil, fmt.Errorf("scan channel ton received daily: %w", err)
                }
                out = append(out, point)
        }
        return out, rows.Err()
}

func (s *StarGiftLifecycleStore) ensureTonGrantTx(ctx context.Context, tx pgx.Tx, userID int64, date int) (int64, error) {
        if _, err := tx.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,0,false)
ON CONFLICT(user_id) DO NOTHING`, userID); err != nil {
                return 0, err
        }
        var balance int64
        var granted bool
        if err := tx.QueryRow(ctx, `SELECT balance_nanoton,granted FROM ton_balances WHERE user_id=$1 FOR UPDATE`, userID).
                Scan(&balance, &granted); err != nil {
                return 0, err
        }
        if granted {
                return balance, nil
        }
        if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton+$2,granted=true,updated_at=now()
WHERE user_id=$1 RETURNING balance_nanoton`, userID, s.tonStartingGrant).Scan(&balance); err != nil {
                return 0, err
        }
        if s.tonStartingGrant > 0 {
                if _, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,date,transaction_id)
VALUES($1,$2,$3,$4,$5)`, userID, s.tonStartingGrant, string(domain.StarsReasonGrant), date, domain.NewStarsTransactionID(true)); err != nil {
                        return 0, err
                }
        }
        return balance, nil
}

func (s *StarGiftLifecycleStore) TonTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
        if userID <= 0 {
                return domain.TonTransactionPage{}, domain.ErrStarGiftOwnerInvalid
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        if _, err := s.TonBalance(ctx, userID); err != nil {
                return domain.TonTransactionPage{}, err
        }
        where, order, args := starsTransactionQueryParts("user_id", "amount_nanoton", userID, query)
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),user_id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),gift_is_unique,
amount_nanoton,date,reason,refunded,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'') FROM ton_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        defer rows.Close()
        items := make([]domain.TonTransaction, 0, query.Limit+1)
        for rows.Next() {
                var item domain.TonTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &item.UserID, &peerType, &item.Peer.ID, &item.GiftID, &item.GiftIsUnique,
                        &item.Amount, &item.Date, &item.Reason, &item.Refunded, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return domain.TonTransactionPage{}, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                items = append(items, item)
        }
        if err := rows.Err(); err != nil {
                return domain.TonTransactionPage{}, err
        }
        page := domain.TonTransactionPage{}
        if len(items) > query.Limit {
                items = items[:query.Limit]
                page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
        }
        page.Transactions = items
        if err := s.db.QueryRow(ctx, `SELECT balance_nanoton FROM ton_balances WHERE user_id=$1`, userID).Scan(&page.Balance); err != nil {
                return domain.TonTransactionPage{}, err
        }
        return page, nil
}

// TonTransactionsByID 按公开交易 ID 批量读取本人 TON 流水
// （payments.getStarsTransactionsByID，ton 分支）；未知 ID 静默跳过。
func (s *StarGiftLifecycleStore) TonTransactionsByID(ctx context.Context, userID int64, ids []string) ([]domain.TonTransaction, error) {
        if userID <= 0 || len(ids) == 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),user_id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),gift_is_unique,
amount_nanoton,date,reason,refunded,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'') FROM ton_transactions WHERE user_id=$1 AND transaction_id = ANY($2)`, userID, ids)
        if err != nil {
                return nil, err
        }
        defer rows.Close()
        byID := make(map[string]domain.TonTransaction, len(ids))
        for rows.Next() {
                var item domain.TonTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &item.UserID, &peerType, &item.Peer.ID, &item.GiftID, &item.GiftIsUnique,
                        &item.Amount, &item.Date, &item.Reason, &item.Refunded, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return nil, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                byID[item.TransactionID] = item
        }
        if err := rows.Err(); err != nil {
                return nil, err
        }
        out := make([]domain.TonTransaction, 0, len(ids))
        for _, id := range ids {
                if item, ok := byID[id]; ok {
                        out = append(out, item)
                }
        }
        return out, nil
}

// Channel Stars/TON ledgers are revenue projections owned by the channel. They
// never receive a starting grant and are deliberately separate from the actor
// administrator's personal balances.
func (s *StarGiftLifecycleStore) ChannelStarsBalance(ctx context.Context, channelID int64) (int64, error) {
        if channelID <= 0 {
                return 0, domain.ErrStarGiftOwnerInvalid
        }
        var balance int64
        err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, channelID).Scan(&balance)
        return balance, err
}

func (s *StarGiftLifecycleStore) ChannelStarsTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
        if channelID <= 0 {
                return domain.StarsTransactionPage{}, domain.ErrStarGiftOwnerInvalid
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.StarsTransactionPage{}, err
        }
        where, order, args := starsTransactionQueryParts("channel_id", "amount", channelID, query)
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),COALESCE(peer_type,''),COALESCE(peer_id,0),amount,date,reason,
refunded,COALESCE(gift_id,0),gift_is_unique,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'')
FROM channel_stars_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
        if err != nil {
                return domain.StarsTransactionPage{}, err
        }
        defer rows.Close()
        items := make([]domain.StarsTransaction, 0, query.Limit+1)
        for rows.Next() {
                var item domain.StarsTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &peerType, &item.Peer.ID, &item.Amount, &item.Date, &item.Reason,
                        &item.Refunded, &item.GiftID, &item.GiftIsUnique, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return domain.StarsTransactionPage{}, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                items = append(items, item)
        }
        if err := rows.Err(); err != nil {
                return domain.StarsTransactionPage{}, err
        }
        page := domain.StarsTransactionPage{}
        if len(items) > query.Limit {
                items = items[:query.Limit]
                page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
        }
        page.Transactions = items
        page.Balance, err = s.ChannelStarsBalance(ctx, channelID)
        return page, err
}

// ChannelStarsTransactionsByID 按公开交易 ID 批量读取频道 Stars 流水；
// 未知 ID 静默跳过。
func (s *StarGiftLifecycleStore) ChannelStarsTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.StarsTransaction, error) {
        if channelID <= 0 || len(ids) == 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),COALESCE(peer_type,''),COALESCE(peer_id,0),amount,date,reason,
refunded,COALESCE(gift_id,0),gift_is_unique,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'')
FROM channel_stars_transactions WHERE channel_id=$1 AND transaction_id = ANY($2)`, channelID, ids)
        if err != nil {
                return nil, err
        }
        defer rows.Close()
        return scanStarsTransactionsByID(rows, ids)
}

func (s *StarGiftLifecycleStore) ChannelTonBalance(ctx context.Context, channelID int64) (int64, error) {
        if channelID <= 0 {
                return 0, domain.ErrStarGiftOwnerInvalid
        }
        var balance int64
        err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM channel_ton_balances WHERE channel_id=$1),0)`, channelID).Scan(&balance)
        return balance, err
}

func (s *StarGiftLifecycleStore) ChannelTonTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
        if channelID <= 0 {
                return domain.TonTransactionPage{}, domain.ErrStarGiftOwnerInvalid
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        where, order, args := starsTransactionQueryParts("channel_id", "amount_nanoton", channelID, query)
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),gift_is_unique,
amount_nanoton,date,reason,refunded,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'')
FROM channel_ton_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        defer rows.Close()
        items := make([]domain.TonTransaction, 0, query.Limit+1)
        for rows.Next() {
                var item domain.TonTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &peerType, &item.Peer.ID, &item.GiftID, &item.GiftIsUnique,
                        &item.Amount, &item.Date, &item.Reason, &item.Refunded, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return domain.TonTransactionPage{}, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                items = append(items, item)
        }
        if err := rows.Err(); err != nil {
                return domain.TonTransactionPage{}, err
        }
        page := domain.TonTransactionPage{}
        if len(items) > query.Limit {
                items = items[:query.Limit]
                page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
        }
        page.Transactions = items
        page.Balance, err = s.ChannelTonBalance(ctx, channelID)
        return page, err
}

// ChannelTonTransactionsByID 按公开交易 ID 批量读取频道 TON 流水；
// 未知 ID 静默跳过。
func (s *StarGiftLifecycleStore) ChannelTonTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.TonTransaction, error) {
        if channelID <= 0 || len(ids) == 0 {
                return nil, nil
        }
        rows, err := s.db.Query(ctx, `SELECT id,COALESCE(transaction_id,''),COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),gift_is_unique,
amount_nanoton,date,reason,refunded,COALESCE(processing,false),COALESCE(failed,false),COALESCE(title,''),COALESCE(description,'')
FROM channel_ton_transactions WHERE channel_id=$1 AND transaction_id = ANY($2)`, channelID, ids)
        if err != nil {
                return nil, err
        }
        defer rows.Close()
        byID := make(map[string]domain.TonTransaction, len(ids))
        for rows.Next() {
                var item domain.TonTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &peerType, &item.Peer.ID, &item.GiftID, &item.GiftIsUnique,
                        &item.Amount, &item.Date, &item.Reason, &item.Refunded, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return nil, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                byID[item.TransactionID] = item
        }
        if err := rows.Err(); err != nil {
                return nil, err
        }
        out := make([]domain.TonTransaction, 0, len(ids))
        for _, id := range ids {
                if item, ok := byID[id]; ok {
                        out = append(out, item)
                }
        }
        return out, nil
}

// scanStarsTransactionsByID 按请求顺序投影查询结果（channel Stars ByID 共用）。
func scanStarsTransactionsByID(rows pgx.Rows, ids []string) ([]domain.StarsTransaction, error) {
        defer rows.Close()
        byID := make(map[string]domain.StarsTransaction, len(ids))
        for rows.Next() {
                var item domain.StarsTransaction
                var peerType string
                if err := rows.Scan(&item.ID, &item.TransactionID, &peerType, &item.Peer.ID, &item.Amount, &item.Date, &item.Reason,
                        &item.Refunded, &item.GiftID, &item.GiftIsUnique, &item.Processing, &item.Failed, &item.Title, &item.Description); err != nil {
                        return nil, err
                }
                item.Peer.Type = domain.PeerType(peerType)
                byID[item.TransactionID] = item
        }
        if err := rows.Err(); err != nil {
                return nil, err
        }
        out := make([]domain.StarsTransaction, 0, len(ids))
        for _, id := range ids {
                if item, ok := byID[id]; ok {
                        out = append(out, item)
                }
        }
        return out, nil
}

// insertAdminLedgerTxnText 写一条带 title/description（раунд 54，админ-комментарий
// транзакции）的用户流水 (ton_transactions; колонка суммы — amount_nanoton)。
// Раунд 55: возвращает публичный transaction_id записанной строки — сервисное
// сообщение messageActionGiftTon должно ссылаться на реальную транзакцию.
func insertAdminLedgerTxnText(ctx context.Context, tx pgx.Tx, ownerID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (string, error) {
        transactionID := domain.NewStarsTransactionID(true)
        _, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,peer_type,peer_id,date,transaction_id,title,description)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, ownerID, amount, string(reason), nullableStarGiftPeerType(peer),
                nullableStarGiftPeerID(peer), date, transactionID, title, desc)
        if err != nil {
                return "", err
        }
        return transactionID, nil
}

// adminLedgerTable — сводка целевой таблицы леджера для adminCreditChannelLedger.
type adminLedgerTable struct {
        name        string
        ownerColumn string
        ton         bool
}

// AdminCreditTon (раунд 54; раунд 55 возвращает публичный transaction_id) —
// административная выдача TON в пользовательский леджер: ensure-грант (ленивая
// инициализация баланса) + кредит + строка ton_transactions с опциональным
// комментарием. Атомарно одной транзакцией.
func (s *StarGiftLifecycleStore) AdminCreditTon(ctx context.Context, userID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if userID <= 0 || amount <= 0 {
                return 0, "", domain.ErrStarsInvalidAmount
        }
        var balance int64
        var transactionID string
        err := withTx(ctx, s.db, "admin credit ton", func(tx pgx.Tx) error {
                if _, err := s.ensureTonGrantTx(ctx, tx, userID, date); err != nil {
                        return err
                }
                if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton+$2,updated_at=now()
WHERE user_id=$1 RETURNING balance_nanoton`, userID, amount).Scan(&balance); err != nil {
                        return err
                }
                id, err := insertAdminLedgerTxnText(ctx, tx, userID, amount, reason, peer, date, title, desc)
                transactionID = id
                return err
        })
        if err != nil {
                return 0, "", err
        }
        return balance, transactionID, nil
}

// AdminDebitTon (раунд 55) — списание TON с пользовательского леджера от имени
// 777000: атомарная проверка остатка (BALANCE_TOO_LOW при недостатке) + строка
// ton_transactions. Используется командами служебных аккаунтов, когда
// отправителем средств назначен обычный аккаунт.
func (s *StarGiftLifecycleStore) AdminDebitTon(ctx context.Context, userID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if userID <= 0 || amount <= 0 {
                return 0, "", domain.ErrStarsInvalidAmount
        }
        var balance int64
        var transactionID string
        err := withTx(ctx, s.db, "admin debit ton", func(tx pgx.Tx) error {
                if _, err := s.ensureTonGrantTx(ctx, tx, userID, date); err != nil {
                        return err
                }
                if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton-$2,updated_at=now()
WHERE user_id=$1 AND balance_nanoton>=$2 RETURNING balance_nanoton`, userID, amount).Scan(&balance); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.ErrStarsInsufficient
                        }
                        return err
                }
                id, err := insertAdminLedgerTxnText(ctx, tx, userID, -amount, reason, peer, date, title, desc)
                transactionID = id
                return err
        })
        if err != nil {
                return 0, "", err
        }
        return balance, transactionID, nil
}

// AdminCreditChannelStars (раунд 54; раунд 55 возвращает transaction_id) —
// выдача звёзд в канальный/групповой леджер (channel_stars_balances +
// channel_stars_transactions). Actor в транзакции — системный аккаунт 777000:
// колонка NOT NULL, а выдача не привязана к учётке администратора, выполнявшего
// команду.
func (s *StarGiftLifecycleStore) AdminCreditChannelStars(ctx context.Context, channelID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        return s.adminCreditChannelLedger(ctx, adminLedgerTable{name: "channel_stars_transactions", ownerColumn: "channel_id"},
                "channel_stars_balances", "balance", false, channelID, amount, reason, peer, date, title, desc)
}

// AdminCreditChannelTon (раунд 54; раунд 55 возвращает transaction_id) —
// TON-аналог по channel_ton_* таблицам (баланс в нанотонах).
func (s *StarGiftLifecycleStore) AdminCreditChannelTon(ctx context.Context, channelID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        return s.adminCreditChannelLedger(ctx, adminLedgerTable{name: "channel_ton_transactions", ownerColumn: "channel_id", ton: true},
                "channel_ton_balances", "balance_nanoton", true, channelID, amount, reason, peer, date, title, desc)
}

func (s *StarGiftLifecycleStore) adminCreditChannelLedger(ctx context.Context, table adminLedgerTable,
        balanceTable, balanceColumn string, ton bool, channelID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if channelID <= 0 || amount <= 0 {
                return 0, "", domain.ErrStarsInvalidAmount
        }
        var balance int64
        var transactionID string
        err := withTx(ctx, s.db, "admin credit channel ledger", func(tx pgx.Tx) error {
                if err := tx.QueryRow(ctx, `INSERT INTO `+balanceTable+`(`+table.ownerColumn+`,`+balanceColumn+`) VALUES($1,$2)
ON CONFLICT(`+table.ownerColumn+`) DO UPDATE SET `+balanceColumn+`=`+balanceTable+`.`+balanceColumn+`+EXCLUDED.`+balanceColumn+`,updated_at=now()
RETURNING `+balanceColumn, channelID, amount).Scan(&balance); err != nil {
                        return err
                }
                transactionID = domain.NewStarsTransactionID(ton)
                amountColumn := "amount"
                if ton {
                        amountColumn = "amount_nanoton"
                }
                _, err := tx.Exec(ctx, `INSERT INTO `+table.name+`(`+table.ownerColumn+`,actor_user_id,`+amountColumn+`,reason,peer_type,peer_id,date,transaction_id,title,description)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, channelID, domain.OfficialSystemUserID, amount, string(reason),
                        string(peer.Type), peer.ID, date, transactionID, title, desc)
                return err
        })
        if err != nil {
                return 0, "", err
        }
        return balance, transactionID, nil
}

// EmojiStakeGame (раунд 55) — состояние игры «Emoji Stake» с ленивым созданием:
// у нового игрока строка отсутствует — она создаётся с новым game_hash (меню
// игры всегда выдаёт валидный hash раунда).
func (s *StarGiftLifecycleStore) EmojiStakeGame(ctx context.Context, userID int64, now int) (domain.EmojiStakeState, error) {
        if userID <= 0 {
                return domain.EmojiStakeState{}, domain.ErrEmojiStakeInvalid
        }
        var row domain.EmojiStakeState
        err := s.db.QueryRow(ctx, `SELECT user_id,game_hash,prev_stake,current_streak,
COALESCE(EXTRACT(EPOCH FROM updated_at)::bigint, 0) FROM emoji_stake_state WHERE user_id=$1`, userID).
                Scan(&row.UserID, &row.GameHash, &row.PrevStake, &row.CurrentStreak, &row.UpdatedAt)
        if err == nil {
                return row, nil
        }
        if !errors.Is(err, pgx.ErrNoRows) {
                return domain.EmojiStakeState{}, fmt.Errorf("emoji stake state: %w", err)
        }
        hash, err := newEmojiStakeGameHash()
        if err != nil {
                return domain.EmojiStakeState{}, err
        }
        _, err = s.db.Exec(ctx, `INSERT INTO emoji_stake_state(user_id,game_hash,prev_stake,current_streak,updated_at)
VALUES($1,$2,0,0,to_timestamp($3))
ON CONFLICT(user_id) DO NOTHING`, userID, hash, now)
        if err != nil {
                return domain.EmojiStakeState{}, fmt.Errorf("emoji stake state create: %w", err)
        }
        // Гонка двух первых чтений: перечитываем строку, чтобы вернуть hash победителя.
        err = s.db.QueryRow(ctx, `SELECT user_id,game_hash,prev_stake,current_streak,
COALESCE(EXTRACT(EPOCH FROM updated_at)::bigint, 0) FROM emoji_stake_state WHERE user_id=$1`, userID).
                Scan(&row.UserID, &row.GameHash, &row.PrevStake, &row.CurrentStreak, &row.UpdatedAt)
        if err != nil {
                return domain.EmojiStakeState{}, fmt.Errorf("emoji stake state reload: %w", err)
        }
        return row, nil
}

// EmojiStakeSettle (раунд 55) — атомарный раунд «Emoji Stake»: ensure-грант
// TON-баланса, атомарное списание ставки (BALANCE_TOO_LOW при недостатке),
// опциональное зачисление выигрыша (обе строки с заголовком «Emoji Stake» и
// peer 777000) и ротация состояния с новым game_hash.
func (s *StarGiftLifecycleStore) EmojiStakeSettle(ctx context.Context, req domain.EmojiStakeSettle) (domain.EmojiStakeResult, error) {
        if req.UserID <= 0 || req.StakeNanoton <= 0 || req.PayoutNanoton < 0 || req.DiceValue < domain.DiceRollMin ||
                req.DiceValue > domain.DiceRollMax || req.Reason == "" || req.Title == "" || req.Date <= 0 {
                return domain.EmojiStakeResult{}, domain.ErrEmojiStakeInvalid
        }
        newHash, err := newEmojiStakeGameHash()
        if err != nil {
                return domain.EmojiStakeResult{}, err
        }
        var result domain.EmojiStakeResult
        err = withTx(ctx, s.db, "emoji stake settle", func(tx pgx.Tx) error {
                if _, err := s.ensureTonGrantTx(ctx, tx, req.UserID, req.Date); err != nil {
                        return err
                }
                // Списание ставки: атомарная проверка остатка — 0 строк (ErrNoRows)
                // означает недостаток средств (BALANCE_TOO_LOW в rpc-маппинге).
                var balanceAfter int64
                if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton-$2,updated_at=now()
WHERE user_id=$1 AND balance_nanoton>=$2 RETURNING balance_nanoton`, req.UserID, req.StakeNanoton).Scan(&balanceAfter); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.ErrEmojiStakeInsufficient
                        }
                        return err
                }
                // Строка списания от имени 777000 (id строки вернём вызывающей стороне).
                debitPeer := domain.Peer{Type: domain.PeerTypeUser, ID: domain.OfficialSystemUserID}
                debitID, err := insertAdminLedgerTxnText(ctx, tx, req.UserID, -req.StakeNanoton, req.Reason, debitPeer, req.Date, req.Title, "")
                if err != nil {
                        return err
                }
                // Выигрыш зачисляется от имени 777000 той же транзакцией.
                creditID := ""
                if req.PayoutNanoton > 0 {
                        id, err := insertAdminLedgerTxnText(ctx, tx, req.UserID, req.PayoutNanoton, req.Reason, debitPeer, req.Date, req.Title, "")
                        if err != nil {
                                return err
                        }
                        creditID = id
                }
                // Серия: победа продлевает, проигрыш сбрасывает.
                streak := 0
                if req.PayoutNanoton > 0 {
                        if err := tx.QueryRow(ctx, `SELECT COALESCE(current_streak, 0) FROM emoji_stake_state WHERE user_id=$1`, req.UserID).Scan(&streak); err != nil && !errors.Is(err, pgx.ErrNoRows) {
                                return err
                        }
                        streak++
                }
                if _, err := tx.Exec(ctx, `INSERT INTO emoji_stake_state(user_id,game_hash,prev_stake,current_streak,updated_at)
VALUES($1,$2,$3,$4,now())
ON CONFLICT(user_id) DO UPDATE SET game_hash=EXCLUDED.game_hash,prev_stake=EXCLUDED.prev_stake,
current_streak=EXCLUDED.current_streak,updated_at=now()`, req.UserID, newHash, req.StakeNanoton, streak); err != nil {
                        return err
                }
                result = domain.EmojiStakeResult{
                        State: domain.EmojiStakeState{
                                UserID: req.UserID, GameHash: newHash, PrevStake: req.StakeNanoton,
                                CurrentStreak: streak, UpdatedAt: req.Date,
                        },
                        PayoutNanoton: req.PayoutNanoton,
                        DebitID:       debitID,
                        CreditID:      creditID,
                }
                return nil
        })
        if err != nil {
                return domain.EmojiStakeResult{}, err
        }
        return result, nil
}

func lifecycleCommandRandomID(parts ...any) int64 {
        sum := sha256.Sum256([]byte(fmt.Sprint(parts...)))
        id := int64(binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
        if id == 0 {
                return 1
        }
        return id
}

// newEmojiStakeGameHash (раунд 55) — свежий hash раунда «Emoji Stake»:
// 32 hex-символа из криптографического источника. Клиент предъявляет hash
// обратно в inputMediaStakeDice, поэтому предсказуемость недопустима.
func newEmojiStakeGameHash() (string, error) {
        buf := make([]byte, 16)
        if _, err := rand.Read(buf); err != nil {
                return "", fmt.Errorf("emoji stake game hash: %w", err)
        }
        return hex.EncodeToString(buf), nil
}

func validLifecyclePeer(peer domain.Peer) bool {
        return peer.ID > 0 && (peer.Type == domain.PeerTypeUser || peer.Type == domain.PeerTypeChannel)
}

func sortedUniqueInt64(values []int64) []int64 {
        out := append([]int64(nil), values...)
        sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
        return out
}

var _ store.StarGiftLifecycleStore = (*StarGiftLifecycleStore)(nil)
