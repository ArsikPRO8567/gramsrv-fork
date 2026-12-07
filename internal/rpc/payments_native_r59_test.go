package rpc

// Раунд 59: форма фиатной оплаты — токенизация на собственном smartglocal-подобном
// эндпоинте (native_provider="smartglocal" + tokenize_url), поля страны/индекса
// отключены, разбор реквизитов из клиентского токена.

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// Форма обязана отдавать smartglocal + tokenize_url с суффиксом, который
// проверяет клиент Telegram Android; страна и индекс отключены (need_country/
// need_zip=false), имя владельца и скрытие Google Pay — прежние.
func TestFiatStarsPaymentFormNativeParamsR59(t *testing.T) {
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
	if provider, ok := form.GetNativeProvider(); !ok || provider != "smartglocal" {
		t.Fatalf("native_provider = %q/%v, want smartglocal", provider, ok)
	}
	params, ok := form.GetNativeParams()
	if !ok {
		t.Fatal("native_params missing")
	}
	json := params.Data
	if !contains(json, `"need_country": false`) || !contains(json, `"need_zip": false`) {
		t.Fatalf("native_params must disable country/zip: %s", json)
	}
	if contains(json, `"need_country": true`) || contains(json, `"need_zip": true`) {
		t.Fatalf("native_params must not request country/zip: %s", json)
	}
	if !contains(json, `"need_cardholder_name": true`) || !contains(json, `"google_pay_hidden": true`) {
		t.Fatalf("native_params lost cardholder/google_pay flags: %s", json)
	}
	if !contains(json, `"tokenize_url": "`) {
		t.Fatalf("native_params lost tokenize_url: %s", json)
	}
	// Суффикс, по которому клиент включает override токенизации.
	const suffix = ".smart-glocal.com/cds/v1/tokenize/card"
	idx := indexOf(json, `"tokenize_url": "`)
	if idx < 0 {
		t.Fatal("unreachable")
	}
	rest := json[idx+len(`"tokenize_url": "`):]
	end := indexOf(rest, `"`)
	if end < 0 || !hasSuffix(rest[:end], suffix) {
		t.Fatalf("tokenize_url %q must end with %s", rest[:end], suffix)
	}
	if !hasPrefix(rest[:end], "https://") {
		t.Fatalf("tokenize_url must be https: %q", rest[:end])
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
