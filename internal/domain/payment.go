// Package domain — платёжные реквизиты (раунд 56).
//
// payment.PaymentCardCredential — «рабочий реквизит», добавляемый
// администратором в админке («Звёзды и Premium»): единственная карта,
// которой сервер принимает оплаты звёзд / Premium / розыгрышей.
// SavedPaymentCredential — реквизит, сохранённый пользователем в аккаунт
// через inputPaymentCredentials(save=true); оплата сохранённой картой
// снова проверяется по списку рабочих реквизитов.
package domain

import "errors"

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
