package rpc

// Раунд 65: локальный платёжный сервер. Корни с wildcard/loopback-хостом
// (TELESRV_PAYMENTS_BASE_URL=0.0.0.0:3030) переписываются в URL, доступный
// клиенту из той же LAN: http://<LAN-IPv4>:3030. Web-слушатель токенизации —
// plain HTTP, поэтому схема локальных корней принудительно http.

import (
	"strings"
	"testing"
)

func TestClientReachablePaymentRootWildcard(t *testing.T) {
	lan := outboundLANIPv4()
	if lan == "" {
		t.Skip("no non-loopback IPv4 interfaces in test env")
	}
	for _, root := range []string{"https://0.0.0.0:3030", "0.0.0.0:3030", "https://localhost:3030", "http://127.0.0.1:3030", "https://[::]:3030"} {
		got := clientReachablePaymentRoot(root)
		want := "http://" + lan + ":3030"
		if got != want {
			t.Fatalf("clientReachablePaymentRoot(%q) = %q, want %q", root, got, want)
		}
	}
}

func TestClientReachablePaymentRootKeepsPublicHost(t *testing.T) {
	for _, root := range []string{"https://telesrv.net", "https://payments.example.com:8443/x"} {
		if got := clientReachablePaymentRoot(root); got != "" {
			t.Fatalf("clientReachablePaymentRoot(%q) = %q, want unchanged (empty)", root, got)
		}
	}
}

func TestPaymentTokenizeBaseURLOverrideOrder(t *testing.T) {
	r := &Router{cfg: Config{PaymentsBaseURL: "https://0.0.0.0:3030", PublicBaseURL: "https://telesrv.net"}}
	got := r.paymentTokenizeBaseURL()
	if !strings.HasPrefix(got, "http://") || strings.Contains(got, "0.0.0.0") || !strings.HasSuffix(got, ":3030") {
		t.Fatalf("paymentTokenizeBaseURL() = %q, want http://<lan>:3030", got)
	}
	// Без локальных корней — публичный домен возвращается как есть.
	r2 := &Router{cfg: Config{PublicBaseURL: "https://telesrv.net"}}
	if got := r2.paymentTokenizeBaseURL(); got != "https://telesrv.net" {
		t.Fatalf("fallback root = %q, want https://telesrv.net", got)
	}
}
