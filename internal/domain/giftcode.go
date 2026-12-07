// Package domain — гифткоды Premium (раунд 56).
//
// Гифткод выдаётся победителю розыгрыша Premium (via_giveaway) или владельцу
// канала как невостребованный приз (unclaimed). Статус проверяется методом
// payments.checkGiftCode, активация — payments.applyGiftCode.
// Активировать могут только пользователи и служебные боты.
package domain

import "errors"

// GiftCodeStatus — жизненный цикл гифткода.
type GiftCodeStatus string

const (
	GiftCodeStatusActive  GiftCodeStatus = "active"
	GiftCodeStatusUsed    GiftCodeStatus = "used"
	GiftCodeStatusExpired GiftCodeStatus = "expired"
)

// GiftCodeSource — кто выпустил код.
type GiftCodeSource string

const (
	GiftCodeSourceGiveaway GiftCodeSource = "giveaway"
	GiftCodeSourceAdmin    GiftCodeSource = "admin"
	// GiftCodeSourceCommand — код, выпущенный командой /premium … is_giftcode
	// (раунд 60): получатель активирует его сам (payments.applyGiftCode) или
	// передаёт другому пользователю через t.me/giftcode-ссылку.
	GiftCodeSourceCommand GiftCodeSource = "command"
)

// GiftCode — один гифткод Premium.
type GiftCode struct {
	Slug           string         `json:"slug"`
	CreatorUserID  int64          `json:"creator_user_id"`
	ChannelID      int64          `json:"channel_id,omitempty"`
	GiveawayMsgID  int            `json:"giveaway_msg_id,omitempty"`
	Months         int            `json:"months"`
	Days           int            `json:"days"`
	ViaGiveaway    bool           `json:"via_giveaway,omitempty"`
	Unclaimed      bool           `json:"unclaimed,omitempty"`
	Source         GiftCodeSource `json:"source"`
	Status         GiftCodeStatus `json:"status"`
	UsedByUserID   int64          `json:"used_by_user_id,omitempty"`
	UsedAt         int            `json:"used_at,omitempty"`
	CreatedAt      int            `json:"created_at"`
}

// Used reports whether the code has already been redeemed.
func (g GiftCode) Used() bool { return g.Status == GiftCodeStatusUsed }

// MaxGiftCodeSlugLen ограничивает длину slug (гифткод-ссылка t.me/giftcode?slug=…).
const MaxGiftCodeSlugLen = 64

var (
	// ErrGiftCodeInvalid — slug не найден или не может быть использован
	// (GIFT_SLUG_INVALID).
	ErrGiftCodeInvalid = errors.New("giftcode: slug invalid")
	// ErrGiftCodeUsed — код уже активирован.
	ErrGiftCodeUsed = errors.New("giftcode: already used")
	// ErrGiftCodeCallerForbidden — активация запрещена (только пользователи
	// и служебные боты).
	ErrGiftCodeCallerForbidden = errors.New("giftcode: caller cannot activate gift codes")
)
