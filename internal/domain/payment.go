// Package domain — платёжные реквизиты (раунд 56).
//
// payment.PaymentCardCredential — «рабочий реквизит», добавляемый
// администратором в админке («Звёзды и Premium»): единственная карта,
// которой сервер принимает оплаты звёзд / Premium / розыгрышей.
// SavedPaymentCredential — реквизит, сохранённый пользователем в аккаунт
// через inputPaymentCredentials(save=true); оплата сохранённой картой
// снова проверяется по списку рабочих реквизитов.
package domain

import (
        "encoding/base64"
        "encoding/json"
        "errors"
        "strings"
)

// PaymentCardCredential — один рабочий реквизит банковской карты.
type PaymentCardCredential struct {
        ID          int64  `json:"id"`
        Label       string `json:"label"`
        CardNumber  string `json:"card_number"`
        ExpiryMonth int    `json:"expiry_month"`
        ExpiryYear  int    `json:"expiry_year"`
        CVC         string `json:"cvc,omitempty"`
        Enabled     bool   `json:"enabled"`
        CreatedAt   int    `json:"created_at"`
        UpdatedAt   int    `json:"updated_at"`
}

// NormalizeCardNumber оставляет только цифры номера карты.
func NormalizeCardNumber(number string) string {
        out := make([]rune, 0, len(number))
        for _, r := range number {
                if r >= '0' && r <= '9' {
                        out = append(out, r)
                }
        }
        return string(out)
}

// MaskedCardNumber — короткий показ для админки: первые 4 и последние 4 цифры.
func MaskedCardNumber(number string) string {
        n := NormalizeCardNumber(number)
        if len(n) <= 8 {
                return n
        }
        return n[:4] + "…" + n[len(n)-4:]
}

// ValidCardNumber — проверка длины нормализованного номера (12–19 цифр).
func ValidCardNumber(number string) bool {
        n := len(NormalizeCardNumber(number))
        return n >= 12 && n <= 19
}

// PaymentCardCredentialUpsertRequest — административная команда записи реквизита.
// ID == 0 создаёт новый реквизит, иначе обновляет существующий.
type PaymentCardCredentialUpsertRequest struct {
        ID              int64
        Label           string
        CardNumber      string
        ExpiryMonth     int
        ExpiryYear      int
        CVC             string
        Enabled         bool
        ExpectedVersion int64
        ActorUserID     int64
        Date            int
        Reason          string
        CommandKey      string
}

// SavedPaymentCredential — реквизит, сохранённый пользователем в аккаунте.
type SavedPaymentCredential struct {
        UserID       int64  `json:"user_id"`
        CredentialID string `json:"credential_id"`
        Title        string `json:"title"`
        CardNumber   string `json:"card_number"`
        CreatedAt    int    `json:"created_at"`
}

var (
        // ErrPaymentCardInvalid — некорректные данные реквизита/карты при оплате.
        ErrPaymentCardInvalid = errors.New("payment: card credentials invalid")
        // ErrPaymentCardNotFound — реквизит не найден.
        ErrPaymentCardNotFound = errors.New("payment: card credentials not found")
        // ErrPaymentCardRejected — карта не входит в список рабочих реквизитов.
        ErrPaymentCardRejected = errors.New("payment: card credentials rejected")
        // ErrStarsOptionInvalid — некорректный вариант покупки звёзд.
        ErrStarsOptionInvalid = errors.New("stars: purchase option invalid")
)

// CardAccepts проверяет входные данные карты (номер + срок + CVC, когда задан)
// против одного рабочего реквизита админки.
func CardAccepts(card PaymentCardCredential, number string, expMonth, expYear int, cvc string) bool {
	if !card.Enabled || card.CardNumber != NormalizeCardNumber(number) {
		return false
	}
	if card.ExpiryMonth > 0 {
		if expMonth != card.ExpiryMonth {
			return false
		}
	}
	if card.ExpiryYear > 0 {
		if expYear != card.ExpiryYear {
			return false
		}
	}
	if card.CVC != "" && card.CVC != cvc {
		return false
	}
	return true
}
// ---- клиентская токенизация карты (раунд 59) ----
//
// Клиент Telegram Android при native_provider="smartglocal" сам POST-ит
// реквизиты на tokenize_url (путь /x.smart-glocal.com/cds/v1/tokenize/card на
// публичном Web-слушателе) и требует ответ {"data":{"token":"..."}}. Токен
// клиент возвращает серверу в inputPaymentCredentials.data
// ({"token":"...","type":"card"}), поэтому сервер кодирует в токен сами
// реквизиты: EncodePaymentCardToken выдаёт "sc1_<base64url(JSON)>",
// DecodePaymentCardToken разворачивает обратно. Проверка против рабочих
// реквизитов админки по-прежнему выполняется в validatePaymentCredentials —
// токен лишь транспорт.

// PaymentCardTokenPayload — реквизиты внутри токена.
type PaymentCardTokenPayload struct {
        Number    string `json:"number"`
        ExpMonth  int    `json:"exp_month"`
        ExpYear   int    `json:"exp_year"`
        CVC       string `json:"cvc"`
}

// PaymentCardTokenPrefix — версия формата токена.
const PaymentCardTokenPrefix = "sc1_"

// EncodePaymentCardToken упаковывает реквизиты карты в непрозрачный токен.
func EncodePaymentCardToken(number string, expMonth, expYear int, cvc string) string {
        payload, err := json.Marshal(PaymentCardTokenPayload{
                Number: NormalizeCardNumber(number), ExpMonth: expMonth, ExpYear: expYear, CVC: cvc,
        })
        if err != nil {
                return ""
        }
        return PaymentCardTokenPrefix + base64.RawURLEncoding.EncodeToString(payload)
}

// DecodePaymentCardToken разворачивает токен обратно в реквизиты. Пустой
// результат означает «не наш токен» — вызов оставляет разбор других раскладок.
func DecodePaymentCardToken(token string) (PaymentCardTokenPayload, bool) {
        token = strings.TrimSpace(token)
        if !strings.HasPrefix(token, PaymentCardTokenPrefix) {
                return PaymentCardTokenPayload{}, false
        }
        raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, PaymentCardTokenPrefix))
        if err != nil {
                return PaymentCardTokenPayload{}, false
        }
        var payload PaymentCardTokenPayload
        if err := json.Unmarshal(raw, &payload); err != nil || payload.Number == "" {
                return PaymentCardTokenPayload{}, false
        }
        return payload, true
}
