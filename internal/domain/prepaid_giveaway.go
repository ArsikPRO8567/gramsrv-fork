package domain

import "errors"

// Предоплаченные розыгрыши канала (раунд 60, prepaidGiveaway#b2539d54 /
// prepaidStarsGiveaway#9a9d77e0). Админка создаёт запись для конкретного
// канала; администраторы канала запускают её сами через
// payments.launchPrepaidGiveaway. Список доступных выдаётся клиенту в
// premium.boostsStatus.prepaid_giveaways.
type (
	// PrepaidGiveawayKind отличает подписочные (premium) и звёздные (stars)
	// предоплаченные розыгрыши.
	PrepaidGiveawayKind string

	// PrepaidGiveawayStatus — жизненный цикл записи.
	PrepaidGiveawayStatus string
)

const (
	PrepaidGiveawayPremium PrepaidGiveawayKind = "premium"
	PrepaidGiveawayStars   PrepaidGiveawayKind = "stars"

	PrepaidGiveawayAvailable PrepaidGiveawayStatus = "available"
	PrepaidGiveawayLaunched  PrepaidGiveawayStatus = "launched"
)

// ChannelPrepaidGiveaway — одна предоплаченная кампания розыгрыша.
type ChannelPrepaidGiveaway struct {
	ID              int64                 `json:"id"`
	GiveawayID      int64                 `json:"giveaway_id"`
	ChannelID       int64                 `json:"channel_id"`
	Kind            PrepaidGiveawayKind   `json:"kind"`
	Months          int                   `json:"months"`
	Quantity        int                   `json:"quantity"`
	Stars           int64                 `json:"stars"`
	Boosts          int                   `json:"boosts"`
	Status          PrepaidGiveawayStatus `json:"status"`
	CreatedBy       int64                 `json:"created_by"`
	CreatedAt       int                   `json:"created_at"`
	LaunchedBy      int64                 `json:"launched_by,omitempty"`
	LaunchedAt      int                   `json:"launched_at,omitempty"`
	LaunchMessageID int                   `json:"launch_message_id,omitempty"`
}

// Valid проверяет согласованность параметров по типу розыгрыша.
func (g ChannelPrepaidGiveaway) Valid() bool {
	if g.ChannelID <= 0 || g.Quantity <= 0 {
		return false
	}
	switch g.Kind {
	case PrepaidGiveawayPremium:
		return g.Months > 0
	case PrepaidGiveawayStars:
		return g.Stars > 0
	default:
		return false
	}
}

// PerUserStars — звёзд на победителя (только для stars-розыгрышей).
func (g ChannelPrepaidGiveaway) PerUserStars() int64 {
	if g.Quantity <= 0 {
		return 0
	}
	return g.Stars / int64(g.Quantity)
}

// ErrPrepaidGiveawayInvalid — некорректные параметры создания/запуска.
var ErrPrepaidGiveawayInvalid = errors.New("prepaid giveaway: invalid parameters")

// ErrPrepaidGiveawayUnavailable — запись отсутствует, чужой канал или уже
// запущена другим администратором.
var ErrPrepaidGiveawayUnavailable = errors.New("prepaid giveaway: unavailable")

// ErrChannelAdminRequired переиспользуется из channel_errors.go.

// PrepaidGiveawayToJSON / преобразования не нужны: purpose выдаёт RPC-слой.

