package domain

// ChannelGiveaway — полная кампания розыгрыша (giveaway) в буст-канале.
// Охватывает оба типа призов: Premium-подписки (Months>0) и звёзды (Stars>0).
// Жизненный цикл: launch (две публикации — messageActionGiveawayLaunch и
// карточка messageMediaGiveaway) → активна до UntilDate → completion
// (результаты + призы победителям, боты в розыгрыше не участвуют).
type ChannelGiveaway struct {
	ID                     int64
	BuyerUserID            int64
	ChannelID              int64
	Kind                   ChannelGiveawayKind
	Months                 int
	Stars                  int64
	PerUserStars           int64
	Quantity               int
	UntilDate              int
	CreatedAt              int
	OnlyNewSubscribers     bool
	WinnersVisible         bool
	PrizeDescription       string
	AdditionalPeers        []Peer
	CountriesISO2          []string
	LaunchServiceMessageID int
	LaunchMessageID        int
	ResultsMessageID       int
	State                  ChannelGiveawayState
	Winners                []int64
	// PurposeCurrency/PurposeAmount — fiat-цена запуска (из инвойса);
	// попадает в service-сообщения победителям, чтобы клиент не показывал
	// заглушку «стоимостью 0».
	PurposeCurrency string
	PurposeAmount   int64
	RandomID        int64
}

type ChannelGiveawayKind string

const (
	ChannelGiveawayKindPremium ChannelGiveawayKind = "premium"
	ChannelGiveawayKindStars   ChannelGiveawayKind = "stars"
)

func (k ChannelGiveawayKind) Valid() bool {
	return k == ChannelGiveawayKindPremium || k == ChannelGiveawayKindStars
}

type ChannelGiveawayState string

const (
	ChannelGiveawayActive    ChannelGiveawayState = "active"
	ChannelGiveawayCompleted ChannelGiveawayState = "completed"
	ChannelGiveawayCancelled ChannelGiveawayState = "cancelled"
)

// Valid 报告启动请求的不可变形状是否完整。随机 id 由 RPC 层生成；
// UntilDate 必须在发起之后且不超过 7 天（官方 giveaway_period_max）。
func (g ChannelGiveaway) ValidLaunch(now int) bool {
	if g.BuyerUserID <= 0 || g.ChannelID <= 0 || !g.Kind.Valid() || g.Quantity <= 0 ||
		g.UntilDate <= now || g.UntilDate > now+7*24*60*60 || g.RandomID == 0 ||
		len(g.AdditionalPeers) > 10 || len(g.CountriesISO2) > 10 ||
		len([]rune(g.PrizeDescription)) > 128 {
		return false
	}
	switch g.Kind {
	case ChannelGiveawayKindPremium:
		return g.Months > 0 && g.Stars == 0 && g.PerUserStars == 0
	case ChannelGiveawayKindStars:
		return g.Stars > 0 && g.PerUserStars > 0 && g.Months == 0 &&
			int64(g.Quantity)*g.PerUserStars == g.Stars
	}
	return false
}

// ChannelGiveawayCompletion — результат завершения одной кампании: выбор
// победителей (боты и админы исключены), начисление призов и публикации.
type ChannelGiveawayCompletion struct {
	Giveaway       ChannelGiveaway
	Winners        []int64
	UnclaimedCount int
	// ResultsSend — публикация результатов в канале (media giveaway results
	// или service action giveaway_results, в зависимости от WinnersVisible).
	ResultsSend SendChannelMessageResult
}

// PrepaidGiveawayCredit — один предоплаченный слот розыгрыша из
// premium.boostsStatus.prepaid_giveaways; списывается при запуске.
type PrepaidGiveawayCredit struct {
	ID        int64
	UserID    int64
	Kind      ChannelGiveawayKind
	Months    int
	Stars     int64
	Quantity  int
	CreatedAt int
	Used      bool
}

// GiveawayLaunchForm — короткоживущая форма запуска Premium-розыгрыша
// (giveaway_launch_forms): неизменяемый снимок цели + цена инвойса.
type GiveawayLaunchForm struct {
	BuyerUserID int64
	FormID      int64
	Giveaway    ChannelGiveaway
	Currency    string
	Amount      int64
	IssuedAt    int
	ExpiresAt   int
}

// GiveawayLaunchSettle — исполнение оплаченной формы запуска.
type GiveawayLaunchSettle struct {
	BuyerUserID     int64
	FormID          int64
	Giveaway        ChannelGiveaway
	Currency        string
	Amount          int64
	Date            int
	OriginAuthKeyID [8]byte
	OriginSessionID int64
}
