package rpc

// Раунды 59/60/61: форма фиатной оплаты. Раунд 61 — сервер сам выступает
// платёжным сервером, но форма снова несёт native_provider="smartglocal" +
// native_params.tokenize_url на СВОЙ HTTPS-эндпоинт (иначе клиент не рисует
// поля ввода реквизитов — регрессия раунда 60); разбор реквизитов из
// клиентского токена sc1_… сохранён для совместимости.

import (
        "context"
        "strings"
        "testing"

        "github.com/iamxvbaba/td/tg"

        "telesrv/internal/domain"
)

// Раунд 61: форма фиатной оплаты с нативным вводом карты на собственный
// tokenize-эндпоинт — платёжный сервер сам бэкенд (токен — opaque-контейнер
// domain.EncodePaymentCardToken, валидация против рабочих реквизитов админки
// в sendPaymentForm). Сохранение реквизитов в аккаунт остаётся включённым.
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
        provider, hasProvider := form.GetNativeProvider()
        if !hasProvider || provider != "smartglocal" {
                t.Fatalf("native_provider must be smartglocal (client renders card fields only for it), got %q present=%v", provider, hasProvider)
        }
        params, hasParams := form.GetNativeParams()
        if !hasParams {
                t.Fatal("native_params must carry the own-server tokenize_url")
        }
        if !strings.Contains(params.Data, paymentTokenizePath) {
                t.Fatalf("native_params.tokenize_url must point to the own endpoint %s, got %s", paymentTokenizePath, params.Data)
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
