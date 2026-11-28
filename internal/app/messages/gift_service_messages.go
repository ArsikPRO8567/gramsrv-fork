// Системные сервисные сообщения о выдаче Stars/TON (раунд 54). Отправитель —
// встроенный официальный аккаунт 777000: официальный клиент рендерит их
// TYPE_GIFT_STARS-сервисным сообщением, а для отправителя-сервиса подставляет
// «Unknown User» (UserObject.isService → StarsTransactionUnknown), что и
// образует сценарий «получение от неизвестного пользователя».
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
// сообщение messageActionGiftStars от 777000 (админ-выдача звёзд).
// grantKey — неизменяемый ключ команды (admin command_id): из него
// выводятся random_id и idempotency-отпечаток, поэтому повтор команды
// не плодит дубли сообщения, а разные команды с одинаковой суммой и датой
// не склеиваются.
func (s *Service) SendSystemGiftStarsServiceMessage(ctx context.Context, recipientUserID int64,
	grantKey string, action domain.MessageGiftStarsAction, date int) error {
	if s == nil || s.messages == nil {
		return domain.ErrMessageEmpty
	}
	if recipientUserID <= 0 || action.Stars <= 0 || action.Currency == "" || action.Amount <= 0 {
		return domain.ErrMessageEmpty
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
		ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars, GiftStars: &action}}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-stars:%s:%d:%d:%d:%d",
		grantKey, recipientUserID, action.Stars, action.Amount, date)))
	_, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
		SenderUserID:           domain.OfficialSystemUserID,
		RecipientUserID:        recipientUserID,
		RandomID:               systemGiftRandomID("stars", grantKey, recipientUserID),
		Date:                   date,
		IdempotencyFingerprint: fingerprint[:],
		Media:                  media,
	})
	return err
}

// SendSystemGiftTonServiceMessage — TON-аналог (messageActionGiftTon).
func (s *Service) SendSystemGiftTonServiceMessage(ctx context.Context, recipientUserID int64,
	grantKey string, action domain.MessageGiftTonAction, date int) error {
	if s == nil || s.messages == nil {
		return domain.ErrMessageEmpty
	}
	if recipientUserID <= 0 || action.CryptoAmount <= 0 || action.CryptoCurrency == "" ||
		action.Currency == "" || action.Amount <= 0 {
		return domain.ErrMessageEmpty
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindService,
		ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftTon, GiftTon: &action}}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("telesrv:admin-gift-ton:%s:%d:%d",
		grantKey, recipientUserID, action.CryptoAmount)))
	_, err := s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
		SenderUserID:           domain.OfficialSystemUserID,
		RecipientUserID:        recipientUserID,
		RandomID:               systemGiftRandomID("ton", grantKey, recipientUserID),
		Date:                   date,
		IdempotencyFingerprint: fingerprint[:],
		Media:                  media,
	})
	return err
}

// systemGiftRandomID — детерминированный nonzero random_id из неизменяемых
// частей гранта (ключ команды + получатель).
func systemGiftRandomID(kind, grantKey string, recipientUserID int64) int64 {
	sum := sha256.Sum256([]byte(fmt.Sprintf("telesrv:system-gift:%s:%s:%d", kind, grantKey, recipientUserID)))
	id := int64(binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if id == 0 {
		return 1
	}
	return id
}
