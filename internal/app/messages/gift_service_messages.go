// Системные сервисные сообщения о выдаче Stars/TON (раунды 54–55). Отправитель
// — встроенный официальный аккаунт 777000 либо выбранный в панели служебный
// аккаунт (флаг service_account): официальный клиент рендерит их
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
	if senderUserID <= 0 || recipientUserID <= 0 || action.Stars <= 0 || action.Currency == "" || action.Amount <= 0 {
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

// SendSystemGiftTonServiceMessage — TON-аналог (messageActionGiftTon).
func (s *Service) SendSystemGiftTonServiceMessage(ctx context.Context, senderUserID, recipientUserID int64,
	grantKey string, action domain.MessageGiftTonAction, date int) error {
	if s == nil || s.messages == nil {
		return domain.ErrMessageEmpty
	}
	if senderUserID <= 0 || recipientUserID <= 0 || action.CryptoAmount <= 0 || action.CryptoCurrency == "" ||
		action.Currency == "" || action.Amount <= 0 {
		return domain.ErrMessageEmpty
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
		ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftTon, GiftTon: &action}}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-ton:%s:%d:%d:%d",
		grantKey, senderUserID, recipientUserID, action.CryptoAmount)))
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
