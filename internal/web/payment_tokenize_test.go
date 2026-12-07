package web

// Раунд 59: эндпоинт клиентской токенизации карт (smartglocal-протокол).

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func tokenizeTestHandler(t *testing.T) http.Handler {
	t.Helper()
	handler, err := NewHandler(Config{
		Addr:          "127.0.0.1:0",
		PublicBaseURL: "https://links.example.test",
		StickerSets:   fakeResolver{},
	})
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	return handler
}

// Полный контур: клиент POST-ит реквизиты → сервер возвращает
// {"data":{"token":...}} → токен разворачивается в те же реквизиты.
func TestPaymentCardTokenizeEndpoint(t *testing.T) {
	handler := tokenizeTestHandler(t)
	body := `{"card":{"number":"4111 1111 1111 1111","expiration_month":"12","expiration_year":"2030","security_code":"123"}}`
	req := httptest.NewRequest(http.MethodPost, "/x.smart-glocal.com/cds/v1/tokenize/card", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-PUBLIC-TOKEN", "telesrv-local")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	resp := rec.Body.String()
	marker := `"token":"sc1_`
	idx := strings.Index(resp, marker)
	if idx < 0 {
		t.Fatalf("response without sc1 token: %s", resp)
	}
	start := idx + len(`"token":"`)
	end := strings.Index(resp[start:], `"`)
	token := resp[start : start+end]
	payload, ok := domain.DecodePaymentCardToken(token)
	if !ok {
		t.Fatalf("token not decodable: %q", token)
	}
	if payload.Number != "4111111111111111" || payload.ExpMonth != 12 || payload.ExpYear != 2030 || payload.CVC != "123" {
		t.Fatalf("payload = %+v", payload)
	}
}

// Кривые запросы отклоняются 400 — клиент покажет PaymentConnectionFailed.
func TestPaymentCardTokenizeRejectsMalformed(t *testing.T) {
	handler := tokenizeTestHandler(t)
	cases := map[string]string{
		"empty":         `{}`,
		"bad month":     `{"card":{"number":"4111111111111111","expiration_month":"13","expiration_year":"2030"}}`,
		"short number":  `{"card":{"number":"4111","expiration_month":"1","expiration_year":"2030"}}`,
		"bad cvc":       `{"card":{"number":"4111111111111111","expiration_month":"1","expiration_year":"2030","security_code":"12"}}`,
		"bad year":      `{"card":{"number":"4111111111111111","expiration_month":"1","expiration_year":"1999"}}`,
		"broken json":   `{"card":`,
	}
	for name, body := range cases {
		req := httptest.NewRequest(http.MethodPost, "/x.smart-glocal.com/cds/v1/tokenize/card", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}
