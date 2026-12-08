package rpc

import (
        "encoding/json"
        "net/http"
        "strconv"
        "strings"
        "time"
)

// Dev-payment provider endpoint. The server itself acts as the payment
// provider: the client opens GET /payments/dev-stars (internal/web checkout
// page) with card input fields, this POST handler validates the entered
// requisites server-side exactly like a real provider would, and only after
// {ok:true} the page posts payment_form_submit back into the Telegram client,
// which then completes the purchase through payments.sendPaymentForm. No card
// data is stored or forwarded: validation is the entire "charge".
//
// Request JSON: {"form_id":"123","card":{"cardholder":"...","number":"...","expiry":"MM/YY","cvv":"..."}}.
// Response JSON: {"ok":true} or {"ok":false,"error":"..."}.
func (r *Router) HandlePaymentForm(w http.ResponseWriter, req *http.Request) {
        w.Header().Set("Cache-Control", "no-store")
        w.Header().Set("Content-Type", "application/json; charset=utf-8")
        w.Header().Set("Referrer-Policy", "no-referrer")

        type cardPayload struct {
                Cardholder string `json:"cardholder"`
                Number     string `json:"number"`
                Expiry     string `json:"expiry"`
                CVV        string `json:"cvv"`
        }
        type paymentPayload struct {
                FormID string      `json:"form_id"`
                Card   cardPayload `json:"card"`
        }
        reply := func(status int, ok bool, message string) {
                w.WriteHeader(status)
                if ok {
                        _, _ = w.Write([]byte(`{"ok":true}`))
                        return
                }
                payload := map[string]any{"ok": false, "error": message}
                _ = json.NewEncoder(w).Encode(payload)
        }
        if req.Method != http.MethodPost {
                reply(http.StatusMethodNotAllowed, false, "POST required")
                return
        }
        var payload paymentPayload
        decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10))
        if err := decoder.Decode(&payload); err != nil {
                reply(http.StatusBadRequest, false, "Malformed payment request.")
                return
        }
        formID, err := strconv.ParseInt(strings.TrimSpace(payload.FormID), 10, 64)
        if err != nil || formID <= 0 {
                reply(http.StatusBadRequest, false, "Malformed form id.")
                return
        }
        if reason, ok := validateDevPaymentCard(payload.Card.Cardholder, payload.Card.Number, payload.Card.Expiry, payload.Card.CVV); !ok {
                reply(http.StatusPaymentRequired, false, reason)
                return
        }
        // Раунд 60: фиксируем успешную серверную валидацию реквизитов. Следующий
        // шаг (payments.sendPaymentForm) предъявит синтетический реквизит
        // {type:"telesrv_dev", form_id}; validatePaymentCredentials примет его
        // только при наличии свежей записи — карточные данные не ходят по MTProto.
        r.markDevPaymentValidated(formID, time.Now())
        reply(http.StatusOK, true, "")
}

// devPaymentValidationTTL — окно, в течение которого успешная серверная
// валидация формы принимается payments.sendPaymentForm. Страница чекаута
// отдаёт payment_form_submit сразу после {ok:true}, поэтому окно короткое.
const devPaymentValidationTTL = 15 * time.Minute

// markDevPaymentValidated запоминает успешную валидацию формы и подчищает
// устаревшие записи того же владельца ключа.
func (r *Router) markDevPaymentValidated(formID int64, now time.Time) {
        if r == nil || formID <= 0 {
                return
        }
        r.devValidatedForms.Store(formID, now.Unix())
}

// devPaymentValidated reports whether the checkout endpoint validated this
// form recently (within devPaymentValidationTTL).
func (r *Router) devPaymentValidated(formID int64, now time.Time) bool {
        if r == nil || formID <= 0 {
                return false
        }
        raw, ok := r.devValidatedForms.Load(formID)
        if !ok {
                return false
        }
        validatedAt, _ := raw.(int64)
        if now.Unix()-validatedAt > int64(devPaymentValidationTTL/time.Second) {
                r.devValidatedForms.Delete(formID)
                return false
        }
        return true
}

// validateDevPaymentCard mirrors the checkout page validation: cardholder
// required, Luhn-valid 12..19 digit number, MM/YY not in the past, CVV 3..4
// digits. It never touches the network and never persists anything.
func validateDevPaymentCard(cardholder, number, expiry, cvv string) (string, bool) {
        if strings.TrimSpace(cardholder) == "" {
                return "Enter the cardholder name.", false
        }
        digits := stripNonDigits(number)
        if len(digits) < 12 || len(digits) > 19 || !luhnValid(digits) {
                return "Enter a valid card number.", false
        }
        month, year, ok := parseCardExpiry(expiry)
        if !ok || !cardExpiryInFuture(month, year, time.Now()) {
                return "Enter a valid expiry date (MM/YY).", false
        }
        cvvDigits := stripNonDigits(cvv)
        if len(cvvDigits) < 3 || len(cvvDigits) > 4 {
                return "Enter a valid CVV.", false
        }
        return "", true
}

func stripNonDigits(value string) string {
        out := make([]byte, 0, len(value))
        for i := 0; i < len(value); i++ {
                c := value[i]
                if c >= '0' && c <= '9' {
                        out = append(out, c)
                }
        }
        return string(out)
}

func luhnValid(digits string) bool {
        sum, dbl := 0, false
        for i := len(digits) - 1; i >= 0; i-- {
                d := int(digits[i] - '0')
                if dbl {
                        d *= 2
                        if d > 9 {
                                d -= 9
                        }
                }
                sum += d
                dbl = !dbl
        }
        return sum%10 == 0
}

func parseCardExpiry(expiry string) (month, year int, ok bool) {
        parts := strings.SplitN(strings.TrimSpace(expiry), "/", 2)
        if len(parts) != 2 {
                return 0, 0, false
        }
        month, err := strconv.Atoi(strings.TrimSpace(parts[0]))
        if err != nil || month < 1 || month > 12 {
                return 0, 0, false
        }
        year, err = strconv.Atoi(strings.TrimSpace(parts[1]))
        if err != nil {
                return 0, 0, false
        }
        if year < 100 {
                year += 2000
        }
        return month, year, true
}

func cardExpiryInFuture(month, year int, now time.Time) bool {
        if year != now.Year() {
                return year > now.Year()
        }
        return month >= int(now.Month())
}
