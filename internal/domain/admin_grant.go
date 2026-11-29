package domain

// AdminBalanceGrant — administrative credit of Stars/TON into any supported
// ledger (round 54). The ledger row is projected into the client history by
// Reason (peer constructor: Fragment / App Store / Play Market / Ads / user
// 777000), while Comment is an optional transaction description stored in the
// ledger's description column — independent of the audit reason, which stays
// admin-only.

// AdminGrantCurrency выбирает леджер: звёзды или TON.
type AdminGrantCurrency string

const (
	AdminGrantCurrencyStars AdminGrantCurrency = "stars"
	AdminGrantCurrencyTon   AdminGrantCurrency = "ton"
)

func (c AdminGrantCurrency) Valid() bool {
	return c == AdminGrantCurrencyStars || c == AdminGrantCurrencyTon
}

// AdminGrantTransactionType — тип транзакции, который администратор выбирает
// в панели. Отображение в клиенте определяется маппингом Reason() ниже:
// Fragment/AppStore/PlayMarket/Ads рисуются стандартными peer-конструкторами
// starsTransaction, а "telegram" указывает реального peer-пользователя 777000
// («Unknown User» — ровно то, что показывает официальный клиент для грантов
// сервисного аккаунта).
type AdminGrantTransactionType string

const (
	AdminGrantTxFragment   AdminGrantTransactionType = "fragment"
	AdminGrantTxGooglePlay AdminGrantTransactionType = "google_play"
	AdminGrantTxAppStore   AdminGrantTransactionType = "app_store"
	AdminGrantTxAds        AdminGrantTransactionType = "ads"
	AdminGrantTxTelegram   AdminGrantTransactionType = "telegram"
	// AdminGrantTxBot (раунд 55) — «Бот для покупки звёзд»: леджерный reason
	// topup_bot проецируется в starsTransactionPeerPremiumBot (@PremiumBot).
	AdminGrantTxBot AdminGrantTransactionType = "bot"
)

func (t AdminGrantTransactionType) Valid() bool {
	switch t {
	case AdminGrantTxFragment, AdminGrantTxGooglePlay, AdminGrantTxAppStore, AdminGrantTxAds,
		AdminGrantTxTelegram, AdminGrantTxBot:
		return true
	}
	return false
}

// Reason — StarsTransactionReason леджерной строки. ТОН-выдача использует те
// же reason-константы: лоадеры/проекции TON-леджера читают то же поле reason.
func (t AdminGrantTransactionType) Reason() StarsTransactionReason {
	switch t {
	case AdminGrantTxGooglePlay:
		return StarsReasonTopupPlayMarket
	case AdminGrantTxAppStore:
		return StarsReasonTopupAppStore
	case AdminGrantTxAds:
		return StarsReasonAds
	case AdminGrantTxBot:
		// Раунд 55: «Бот для покупки звёзд» — тот же reason, что и у
		// пополнения через @PremiumBot (starsTransactionPeerPremiumBot).
		return StarsReasonTopupBot
	case AdminGrantTxTelegram:
		return StarsReasonAdjust
	default:
		// Fragment: классический канал пополнения (starsTransactionPeerFragment).
		return StarsReasonTopup
	}
}

// Peer — леджерный counterpart: тип "telegram" указывает выбранного
// отправителя-сервисного аккаунта (по умолчанию 777000 — «Unknown User»);
// остальные типы рисуются клиентскими peer-конструкторами и идут с пустым
// peer. Раунд 55: отправитель «неизвестного пользователя» выбирается в
// панели из аккаунтов с флагом service_account.
func (t AdminGrantTransactionType) Peer(senderUserID int64) Peer {
	if t == AdminGrantTxTelegram && senderUserID > 0 {
		return Peer{Type: PeerTypeUser, ID: senderUserID}
	}
	if t == AdminGrantTxTelegram {
		return Peer{Type: PeerTypeUser, ID: OfficialSystemUserID}
	}
	return Peer{}
}

// AdminBalanceGrantRequest — одна административная выдача. Amount хранится в
// минимальных единицах выбранной валюты (звёзды; нанотоны для TON).
type AdminBalanceGrantRequest struct {
	Target          Peer
	Currency        AdminGrantCurrency
	TransactionType AdminGrantTransactionType
	Amount          int64
	// SenderUserID (раунд 55) — сервисный аккаунт, от имени которого уходит
	// сервисное сообщение и будет записана транзакция (0 = 777000).
	SenderUserID int64
	Comment      string
	Date         int
}
