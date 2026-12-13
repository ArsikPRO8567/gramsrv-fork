package domain

import "unicode/utf8"

// Раунд 64: факт-чеки (factCheck#b89bfccf) — пояснительный текст
// независимого факт-чекера под постами каналов. Документация:
// https://corefork.telegram.org/methods#working-with-fact-checks,
// https://corefork.telegram.org/api/factcheck.
const (
	// MaxFactCheckLength — серверный предел UTF-8 длины текста факт-чека
	// (appConfig.factcheck_length_limit дублирует его для клиентов).
	MaxFactCheckLength = 512
	// MaxFactCheckEntityCount ограничивает entity-разметку факт-чека.
	MaxFactCheckEntityCount = MaxMessageEntityCount
)

// MessageFactCheck — серверная модель факт-чека поста канала.
// TL-проекция: factCheck#b89bfccf flags:# need_check:flags.0?true
// country:flags.1?string text:flags.1?TextWithEntities hash:long.
// Сервер всегда отдаёт полный текст (need_check не выставляется), hash
// вычисляется из содержимого и служит ключом клиентского кэша.
type MessageFactCheck struct {
	// Country — двухбуквенный код страны; messages.editFactCheck страну
	// не принимает, поле зарезервировано и хранится пустым.
	Country string
	Text    string
	// Entities — разметка текста факт-чека (bold/italic/custom_emoji…).
	Entities []MessageEntity
	// Hash — ключ кэша клиента (content hash); заполняется хранилищем.
	Hash int64
}

// FactCheckHash вычисляет стабильный content-hash факт-чека: клиенты
// кэшируют полные факт-чеки по hash (https://corefork.telegram.org/api/factcheck)
// и не перезапрашивают getFactCheck, пока hash не изменился. Изменение
// country или text меняет hash; entity-разметка на hash не влияет —
// клиент рендерит её вместе с текстом из того же ответа.
func FactCheckHash(country, text string) int64 {
	var h uint64 = 14695981039346656037 // FNV-1a 64-bit offset basis
	for _, b := range []byte(country) {
		h ^= uint64(b)
		h *= 1099511628211 // FNV-1a 64-bit prime
	}
	h ^= 0x1f
	h *= 1099511628211
	for _, b := range []byte(text) {
		h ^= uint64(b)
		h *= 1099511628211
	}
	if h == 0 {
		h = 1
	}
	return int64(h)
}

// ValidateFactCheckText проверяет длину текста факт-чека (UTF-8 символы).
// Пустой текст допустим только как признак удаления — вызывающий слой
// трактует его как messages.deleteFactCheck.
func ValidateFactCheckText(text string) error {
	if utf8.RuneCountInString(text) > MaxFactCheckLength {
		return ErrFactCheckTextTooLong
	}
	return nil
}

// SetChannelFactCheckRequest — выставление (Text != "") или снятие (Text == "")
// факт-чека поста канала (messages.editFactCheck / messages.deleteFactCheck).
type SetChannelFactCheckRequest struct {
	UserID    int64
	ChannelID int64
	MsgID     int
	Text      string
	Entities  []MessageEntity
	// Date — unix-сек момента операции (fixация updated_at).
	Date int
}
