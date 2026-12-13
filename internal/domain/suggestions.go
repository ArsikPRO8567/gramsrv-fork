package domain

// Раунд 66: suggestions — подсказки-уведомления вверху чатов
// (help.getPromoData → help.promoData). Документация:
// https://corefork.telegram.org/api/config#suggestions.
//
// Клиенты (Android DrKLO DialogsActivity, Desktop Data::PromoSuggestions)
// рисуют по ответу два вида баннеров:
//   - кастомное уведомление (custom_pending_suggestion,
//     help.pendingSuggestion#e7e82e12) с готовыми title/description/url —
//     настраивается оператором в админке и показывается всем пользователям;
//   - базовые подсказки (pending_suggestions, Vector<string>) — по
//     идентификатору клиент подставляет собственные тексты и действие.
//
// Закрытие подсказки (крестик баннера, joining программы) идёт через
// help.dismissSuggestion(peer=inputPeerEmpty, suggestion) и хранится на
// сервере: закрытая подсказка перестаёт попадать в ответ для этого
// пользователя, а весь список закрытий возвращается в dismissed_suggestions
// (клиенты используют его в том числе для inverted suggestions вроде
// BIRTHDAY_CONTACTS_TODAY).
const (
	// PromoDataTTL — через сколько секунд клиент обязан переспросить
	// help.getPromoData (help.promoData.expires).
	PromoDataTTL = 3600

	// SuggestionPremiumSMSJobs — базовая подсказка peer-to-peer login
	// program: пользователь с доступом к программе (users.smsjobs_available,
	// миграция 0216), ещё не подключивший её, видит приглашение «Premium за
	// смс»; клик открывает меню подключения (Android: SMSSubscribeSheet через
	// tg://settings/premium_sms). При подключении (smsjobs.join → STATE_JOINED)
	// клиент сам удаляет подсказку и шлёт dismissSuggestion.
	SuggestionPremiumSMSJobs = "PREMIUM_SMSJOBS"

	// SuggestionCustomPrefix — префикс идентификаторов кастомного
	// уведомления (админка, вкладка «Рассылки»). Каждая публикация
	// генерирует новый идентификатор, поэтому уведомление появляется у
	// всех пользователей заново даже после закрытия прежней подсказки.
	SuggestionCustomPrefix = "custom_"

	// MaxCustomSuggestionTitle — предел длины заголовка кастомного уведомления.
	MaxCustomSuggestionTitle = 256
	// MaxCustomSuggestionDescription — предел длины описания.
	MaxCustomSuggestionDescription = 1024
	// MaxCustomSuggestionURL — предел длины ссылки кастомного уведомления
	// (https:// или tg:// deep link).
	MaxCustomSuggestionURL = 512
	// MaxSuggestionIDLength — предел длины идентификатора подсказки
	// (миграция 0218: character varying(64)).
	MaxSuggestionIDLength = 64
)

// CustomSuggestion — активное кастомное уведомление для всех пользователей
// (promo_custom_suggestion, миграция 0218).
type CustomSuggestion struct {
	// Suggestion — публичный идентификатор для help.dismissSuggestion.
	Suggestion  string
	Title       string
	Description string
	// URL открывается по клику на баннер (клиент: UrlClickHandler::Open).
	URL string
	// Enabled — баннер отдаётся в help.getPromoData.
	Enabled bool
	// UpdatedAt — unix-сек последней публикации.
	UpdatedAt int
}

// PromoSuggestions — снимок подсказок пользователя для одного ответа
// help.getPromoData.
type PromoSuggestions struct {
	// Expires — unix-сек, когда клиент должен переспросить.
	Expires int
	// PendingSuggestions — базовые подсказки (без закрытых).
	PendingSuggestions []string
	// DismissedSuggestions — все закрытия пользователя (включая inverted).
	DismissedSuggestions []string
	// Custom — активное кастомное уведомление (nil — не отдавать).
	Custom *CustomSuggestion
}
