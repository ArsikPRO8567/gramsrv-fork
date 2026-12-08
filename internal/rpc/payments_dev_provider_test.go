package rpc

// Раунд 60: сервер сам выступает платёжным провайдером для веб-чекаута
// /payments/dev-stars. Синтетический реквизит {type:"telesrv_dev", form_id}
// принимается validatePaymentCredentials только после успешной серверной
// валидации формы (markDevPaymentValidated) и в пределах TTL; карточные
// данные по MTProto не ходят.

import (
        "strconv"
        "testing"
        "time"

        "github.com/iamxvbaba/td/clock"
        "github.com/iamxvbaba/td/tg"
        "go.uber.org/zap/zaptest"
)

func TestDevPaymentCredentialRequiresServerValidation(t *testing.T) {
        r := New(Config{DC: 2}, Deps{}, zaptest.NewLogger(t), clock.System)

        payload := func(formID int64) *tg.InputPaymentCredentials {
                return &tg.InputPaymentCredentials{Data: tg.DataJSON{
                        Data: `{"type":"telesrv_dev","form_id":"` + strconv.FormatInt(formID, 10) + `"}`,
                }}
        }

        // Без серверной валидации реквизит отклоняется.
        if _, err := r.validatePaymentCredentials(nil, 42, payload(70001)); err == nil {
                t.Fatal("telesrv_dev credential accepted without server-side validation")
        }

        // После успешной валидации формы принимается.
        r.markDevPaymentValidated(70001, time.Now())
        card, err := r.validatePaymentCredentials(nil, 42, payload(70001))
        if err != nil {
                t.Fatalf("validated form rejected: %v", err)
        }
        if card.Number != "" {
                t.Fatalf("dev credential must not carry card data, got %q", card.Number)
        }

        // Чужая форма не принимается.
        if _, err := r.validatePaymentCredentials(nil, 42, payload(99999)); err == nil {
                t.Fatal("unvalidated foreign form accepted")
        }

        // Просроченная валидация отклоняется.
        r.markDevPaymentValidated(70002, time.Now().Add(-devPaymentValidationTTL-time.Minute))
        if _, err := r.validatePaymentCredentials(nil, 42, payload(70002)); err == nil {
                t.Fatal("expired validation accepted")
        }
}

func TestParseDevPaymentCredential(t *testing.T) {
        if formID, ok := parseDevPaymentCredential(`{"type":"telesrv_dev","form_id":"123"}`); !ok || formID != 123 {
                t.Fatalf("parse = %d, %v", formID, ok)
        }
        if _, ok := parseDevPaymentCredential(`{"type":"card","card_number":"4111111111111111"}`); ok {
                t.Fatal("card payload must not be treated as dev credential")
        }
        if _, ok := parseDevPaymentCredential(`{"type":"telesrv_dev","form_id":"0"}`); ok {
                t.Fatal("zero form id rejected")
        }
        if _, ok := parseDevPaymentCredential(`not-json`); ok {
                t.Fatal("garbage rejected")
        }
}
