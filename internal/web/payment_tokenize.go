package web

// Раунд 59: клиентская токенизация банковской карты для нативной формы оплаты.
//
// Клиент Telegram Android при paymentForm.native_provider="smartglocal" сам
// POST-ит реквизиты на native_params.tokenize_url и требует ответ вида
// {"data":{"token":"..."}} (PaymentFormActivity: URL обязан оканчиваться на
// ".smart-glocal.com/cds/v1/tokenize/card", иначе override игнорируется).
// Путь ниже ("/x.smart-glocal.com/cds/v1/tokenize/card") выбран так, чтобы
// полный URL вида https://<public-base>/x.smart-glocal.com/cds/v1/tokenize/card
// проходил обе проверки клиента (https:// + суффикс), оставаясь нашим
// собственным маршрутом. Токен — непрозрачный контейнер реквизитов
// (domain.EncodePaymentCardToken): клиент вернёт его серверу в
// inputPaymentCredentials.data, и только там происходит настоящая проверка
// против рабочих реквизитов админки.

import (
	"encoding/json"
	"io"
	"net/http"

	"telesrv/internal/domain"
)

// paymentTokenizeMaxBody — разумный предел тела токенизации (одна карта).
const paymentTokenizeMaxBody = 16 << 10

// paymentTokenizeRequest — тело запроса клиента smartglocal.
type paymentTokenizeRequest struct {
	Card struct {
		Number          string      `json:"number"`
		ExpirationMonth interface{} `json:"expiration_month"`
		ExpirationYear  interface{} `json:"expiration_year"`
		SecurityCode    string      `json:"security_code"`
	} `json:"card"`
}

// paymentTokenizeResponse — тело ответа, ожидаемое клиентом.
type paymentTokenizeResponse struct {
	Data struct {
		Token string `json:"token"`
	} `json:"data"`
}

// paymentCardTokenize обрабатывает POST /x.smart-glocal.com/cds/v1/tokenize/card.
// Формат входа повторяет клиента: {"card":{"number","expiration_month",
// "expiration_year","security_code"}} — месяцы/год приходят строками
// ("02"/"2030"), поэтому поля разбираются либерально. Кривая карта → 400
// (клиент покажет «PaymentConnectionFailed»); валидная по форме — токен,
// отклонение по списку рабочих реквизитов произойдёт позже, на
// payments.sendPaymentForm (PAYMENT_CREDENTIALS_INVALID).
func (h *handler) paymentCardTokenize(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, paymentTokenizeMaxBody))
	if err != nil {
		writePaymentTokenizeError(w, http.StatusBadRequest, "request body too large")
		return
	}
	var req paymentTokenizeRequest
	if err := json.Unmarshal(body, &req); err != nil || req.Card.Number == "" {
		writePaymentTokenizeError(w, http.StatusBadRequest, "malformed tokenize request")
		return
	}
	number := domain.NormalizeCardNumber(req.Card.Number)
	if len(number) < 12 || len(number) > 19 {
		writePaymentTokenizeError(w, http.StatusBadRequest, "invalid card number")
		return
	}
	month := looseInt(req.Card.ExpirationMonth)
	if month < 1 || month > 12 {
		writePaymentTokenizeError(w, http.StatusBadRequest, "invalid expiration month")
		return
	}
	year := looseInt(req.Card.ExpirationYear)
	if year > 0 && year < 100 {
		year += 2000
	}
	if year < 2000 || year > 2100 {
		writePaymentTokenizeError(w, http.StatusBadRequest, "invalid expiration year")
		return
	}
	cvc := digitsOnly(req.Card.SecurityCode)
	if len(cvc) > 0 && (len(cvc) < 3 || len(cvc) > 4) {
		writePaymentTokenizeError(w, http.StatusBadRequest, "invalid security code")
		return
	}
	token := domain.EncodePaymentCardToken(number, month, year, cvc)
	if token == "" {
		writePaymentTokenizeError(w, http.StatusInternalServerError, "token encode failed")
		return
	}
	var out paymentTokenizeResponse
	out.Data.Token = token
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

func writePaymentTokenizeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "message": message}})
}

// looseInt берёт число из строки или JSON-числа (клиент присылает "02"/2030).
func looseInt(value interface{}) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case string:
		out := 0
		for _, r := range typed {
			if r < '0' || r > '9' {
				return 0
			}
			out = out*10 + int(r-'0')
		}
		return out
	default:
		return 0
	}
}

// digitsOnly оставляет только цифры.
func digitsOnly(value string) string {
	out := make([]byte, 0, len(value))
	for _, r := range value {
		if r >= '0' && r <= '9' {
			out = append(out, byte(r))
		}
	}
	return string(out)
}
