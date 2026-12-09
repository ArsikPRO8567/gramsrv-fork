// Системные сервисные сообщения о выдаче Stars/TON/Premium (раунды 54–56).
// Отправитель — встроенный официальный аккаунт 777000 либо выбранный в панели
// служебный аккаунт (флаг service_account): официальный клиент рендерит их
// TYPE_GIFT_STARS-сервисным сообщением, а для отправителя-сервиса подставляет
// «Unknown User» (UserObject.isService → StarsTransactionUnknown), что и
// образует сценарий «получение от неизвестного пользователя».
//
// Раунд 55: сервисное сообщение воспроизводит формат продуктивного сервера —
// currency=USD в центах, crypto_currency=TON в нанотонах (цена в заголовке),
// stars для звёзд и публичный transaction_id строки леджера (привязка к
// транзакции в истории баланса). Сообщение попадает в диалог получателя с
// отправителем: 777000 по умолчанию, иной служебный аккаунт по выбору панели.
//
// Раунд 56: выдача TON тоже использует messageActionGiftStars (crypto-пара —
// цена «n TON (~ n $)», stars=0) вместо messageActionGiftTon: у клиента
// заголовок GiftTon — фиксированная строка ActionGiftTonInbound без имени
// отправителя, а у GiftStars заголовок собирается из ActionGiftInbound
// с un1 = отправитель («Неизвестный пользователь» для сервиса) — вариант
// «[пользователь] отправил подарок стоимостью n TON (~ n $)». Появилась
// выдача Premium (messageActionGiftPremium с crypto-парой и days).
//
// Отправка идёт через полный private-send агрегат хранилища (двойной бокс +
// update-события), поэтому сообщение видно и в онлайн-пуше, и в getHistory —
// в отличие от сырых message.Create-вставок логин-кодов.
package messages

import (
        "context"
        "crypto/sha256"
        "encoding/binary"
        "fmt"

        "telesrv/internal/domain"
)

// SendSystemGiftStarsServiceMessage отправляет получателю userID сервисное
// сообщение messageActionGiftStars от senderUserID (админ-выдача звёзд).
// grantKey — неизменяемый ключ команды (admin command_id): из него
// выводятся random_id и idempotency-отпечаток, поэтому повтор команды
// не плодит дубли сообщения, а разные команды с одинаковой суммой и датой
// не склеиваются.
func (s *Service) SendSystemGiftStarsServiceMessage(ctx context.Context, senderUserID, recipientUserID int64,
        grantKey string, action domain.MessageGiftStarsAction, date int) error {
        if s == nil || s.messages == nil {
                return domain.ErrMessageEmpty
        }
        // Раунд 56: Stars=0 легален для чисто TON-выдачи (crypto-пара несёт цену).
        if senderUserID <= 0 || recipientUserID <= 0 || action.Currency == "" || action.Amount <= 0 {
                return domain.ErrMessageEmpty
        }
        if action.Stars <= 0 && (action.CryptoCurrency == "" || action.CryptoAmount <= 0) {
                return domain.ErrMessageEmpty
        }
        media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars, GiftStars: &action}}
        fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-stars:%s:%d:%d:%d:%d:%d",
                grantKey, senderUserID, recipientUserID, action.Stars, action.Amount, date)))
        _, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:           senderUserID,
                RecipientUserID:        recipientUserID,
                RandomID:               systemGiftRandomID("stars", grantKey, senderUserID, recipientUserID),
                Date:                   date,
                IdempotencyFingerprint: fingerprint[:],
                Media:                  media,
        })
        return err
}

// SendSystemGiftTonServiceMessage отправляет получателю userID сервисное
// сообщение messageActionGiftTon#a8a3c699 от senderUserID (админ-выдача TON).
//
// Раунд 58 — возврат к формату продуктивного сервера (скриншот с прода кода
// Дурова): клиент рисует заголовок ActionGiftTonInbound с чисто фиат-ценой
// (currency/amount) — «Неизвестный пользователь отправил Вам подарок
// стоимостью $2.83» — и карточку диаманта TON с суммой в нанотонах
// (crypto-пара). transaction_id на проводе НЕ задаётся (flags.0 отключён):
// с ним клиент печатает «N.NN TON (~ $X)» — это и есть неверный вид
// раундов 55/56. BalanceAfter кодируется как и для GiftStars — привязывает
// non-PTS updateStarsBalance (StarsTonAmount) к сообщению.
func (s *Service) SendSystemGiftTonServiceMessage(ctx context.Context, senderUserID, recipientUserID int64,
        grantKey string, action domain.MessageGiftTonAction, date int) error {
        if s == nil || s.messages == nil {
                return domain.ErrMessageEmpty
        }
        if senderUserID <= 0 || recipientUserID <= 0 || action.Currency == "" || action.Amount <= 0 ||
                action.CryptoCurrency == "" || action.CryptoAmount <= 0 {
                return domain.ErrMessageEmpty
        }
        media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftTon, GiftTon: &action}}
        fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-ton:%s:%d:%d:%d:%d",
                grantKey, senderUserID, recipientUserID, action.Amount, date)))
        _, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:           senderUserID,
                RecipientUserID:        recipientUserID,
                RandomID:               systemGiftRandomID("ton", grantKey, senderUserID, recipientUserID),
                Date:                   date,
                IdempotencyFingerprint: fingerprint[:],
                Media:                  media,
        })
        return err
}

// SendSystemGiftPremiumServiceMessage — сервисное сообщение о выдаче
// Premium-подписки (messageActionGiftPremium#48e91302): заголовок клиента —
// ActionGiftInbound («[пользователь] отправил(а) Вам подарок стоимостью
// N TON (~ $X)»: un1 = отправитель, цена из crypto-пары flags.0), медиа —
// блок премиум-подарка из набора премиум-стикеров по числу месяцев.
// days — длительность подписки в днях, message — опциональная подпись.
func (s *Service) SendSystemGiftPremiumServiceMessage(ctx context.Context, senderUserID, recipientUserID int64,
        grantKey string, action domain.MessageGiftPremiumAction, date int) error {
        if s == nil || s.messages == nil {
                return domain.ErrMessageEmpty
        }
        if senderUserID <= 0 || recipientUserID <= 0 || action.Currency == "" || action.Amount <= 0 || action.Days <= 0 {
                return domain.ErrMessageEmpty
        }
        if action.CryptoAmount <= 0 || action.CryptoCurrency == "" {
                return domain.ErrMessageEmpty
        }
        media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftPremium, GiftPremium: &action}}
        fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-premium:%s:%d:%d:%d:%d",
                grantKey, senderUserID, recipientUserID, action.Days, action.CryptoAmount)))
        _, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:           senderUserID,
                RecipientUserID:        recipientUserID,
                RandomID:               systemGiftRandomID("premium", grantKey, senderUserID, recipientUserID),
                Date:                   date,
                IdempotencyFingerprint: fingerprint[:],
                Media:                  media,
        })
        return err
}

// SendSystemGiftCodeServiceMessage — сервисное сообщение messageActionGiftCode
// о выданном гифткоде (раунд 62: /premium is_giftcode/as_prize и настраиваемая
// выдача premium в админке). Полная цена приза (currency/amount/crypto-пара)
// заполняется только для «призовых» сообщений (as_prize); Days — нормализованный
// диапазон месяцев стикера (1-5 зелёный / 6-11 синий / 12+ красный).
func (s *Service) SendSystemGiftCodeServiceMessage(ctx context.Context, senderUserID, recipientUserID int64,
        grantKey string, action domain.MessageGiftCodeAction, date int) error {
        if s == nil || s.messages == nil {
                return domain.ErrMessageEmpty
        }
        if senderUserID <= 0 || recipientUserID <= 0 || action.Days <= 0 || action.Slug == "" {
                return domain.ErrMessageEmpty
        }
        media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftCode, GiftCode: &action}}
        fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-code:%s:%d:%d:%s:%d",
                grantKey, senderUserID, recipientUserID, action.Slug, date)))
        _, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
                SenderUserID:           senderUserID,
                RecipientUserID:        recipientUserID,
                RandomID:               systemGiftRandomID("giftcode", grantKey, senderUserID, recipientUserID),
                Date:                   date,
                IdempotencyFingerprint: fingerprint[:],
                Media:                  media,
        })
        return err
}

// systemGiftRandomID — детерминированный nonzero random_id из неизменяемых
// частей гранта (ключ команды + отправитель + получатель).
func systemGiftRandomID(kind, grantKey string, senderUserID, recipientUserID int64) int64 {
        sum := sha256.Sum256([]byte(fmt.Sprintf("telesrv:system-gift:%s:%s:%d:%d", kind, grantKey, senderUserID, recipientUserID)))
        id := int64(binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
        if id == 0 {
                return 1
        }
        return id
}
