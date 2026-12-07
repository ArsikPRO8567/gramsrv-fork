package rpc

// Раунды 59/60: форма фиатной оплаты. Раунд 60 — сервер сам выступает
// платёжным сервером (без native_provider/tokenize_url); разбор реквизитов
// из клиентского токена sc1_… сохранён для совместимости.

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// Раунд 60: форма фиатной оплаты БЕЗ native_provider/tokenize_url — сервер сам
// выступает платёжным сервером: реквизиты приходят по MTProto
// (sendPaymentForm/inputPaymentCredentials) и валидируются на бэкенде.
// Сохранение реквизитов в аккаунт остаётся включённым.
func TestFiatStarsPaymentFormServerSideR60(t *testing.T) {
	r, sender, _, _ := starGiftTestRouter(t)
	ctx := WithUserID(context.Background(), sender.ID)
	opt := r.devStarsTopupOptions(ctx)[0]
	inv := &tg.InputInvoiceStars{Purpose: &tg.InputStorePaymentStarsTopup{
		Stars: opt.Stars, Currency: opt.Currency, Amount: opt.Amount,
	}}
	formRes, err := r.onPaymentsGetPaymentForm(ctx, &tg.PaymentsGetPaymentFormRequest{Invoice: inv})
	if err != nil {
		t.Fatalf("getPaymentForm: %v", err)
	}
	form, ok := formRes.(*tg.PaymentsPaymentForm)
	if !ok {
		t.Fatalf("form = %T", formRes)
	}
	if _, ok := form.GetNativeProvider(); ok {
		t.Fatalf("native_provider must be absent (server is the payment server), got %q", func() string {
			v, _ := form.GetNativeProvider()
			return v
		}())
	}
	if _, ok := form.GetNativeParams(); ok {
		t.Fatal("native_params must be absent (no external tokenization)")
	}
	if !form.CanSaveCredentials || !form.PasswordMissing {
		t.Fatalf("can_save_credentials=%v password_missing=%v, want true/true", form.CanSaveCredentials, form.PasswordMissing)
	}
}

// Реквизиты из клиентского токена sc1_… разворачиваются; прежние раскладки
// (raw JSON с card_number) продолжают работать.
func TestParsePaymentCardDataTokenAndLegacy(t *testing.T) {
	token := domain.EncodePaymentCardToken(testCardNumber, 12, 30, "123")
	if token == "" {
		t.Fatal("empty token")
	}
	card, ok := parsePaymentCardData(`{"token":"` + token + `","type":"card"}`)
	if !ok {
		t.Fatal("token credentials rejected")
	}
	if card.Number != testCardNumber || card.ExpMonth != 12 || card.ExpYear != 2030 || card.CVC != "123" {
		t.Fatalf("token card = %+v", card)
	}
	// Токен с битым префиксом/мусором отклоняется, а не падает.
	if _, ok := parsePaymentCardData(`{"token":"garbage","type":"card"}`); ok {
		t.Fatal("garbage token accepted")
	}
	// Легаси-раскладка Android/desktop сохранена.
	card, ok = parsePaymentCardData(`{"card_number":"4111111111111111","expire_month":12,"expire_year":28,"cvc":"456"}`)
	if !ok || card.Number != testCardNumber || card.ExpYear != 2028 || card.CVC != "456" {
		t.Fatalf("legacy card = %+v ok=%v", card, ok)
	}
	// Двузначный год внутри токена разворачивается в четырёхзначный.
	token2 := domain.EncodePaymentCardToken(testCardNumber, 6, 30, "999")
	card, ok = parsePaymentCardData(`{"token":"` + token2 + `"}`)
	if !ok || card.ExpYear != 2030 {
		t.Fatalf("token two-digit year = %+v ok=%v", card, ok)
	}
}

func contains(haystack, needle string) bool {
	return indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func hasSuffix(s, suffix string) bool { return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix }
func hasPrefix(s, prefix string) bool { return len(s) >= len(prefix) && s[:len(prefix)] == prefix }
