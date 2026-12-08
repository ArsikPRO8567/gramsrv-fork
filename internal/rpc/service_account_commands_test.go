package rpc

// Раунды 55/61: разбор команд служебного аккаунта 777000.

import (
	"testing"

	"telesrv/internal/domain"
)

func TestParseServiceAccountCommand(t *testing.T) {
	cmd, ok := parseServiceAccountCommand("/premium 6 user:100100")
	if !ok || cmd.Kind != "premium" || cmd.Months != 6 ||
		cmd.Recipient.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 100100}) || cmd.Sender.Peer.ID != 0 {
		t.Fatalf("cmd = %+v ok=%v", cmd, ok)
	}
	cmd, ok = parseServiceAccountCommand("/stars 500 me")
	if !ok || cmd.Kind != "stars" || cmd.Stars != 500 || !cmd.Recipient.Me {
		t.Fatalf("cmd = %+v ok=%v", cmd, ok)
	}
	cmd, ok = parseServiceAccountCommand("/ton 1.0005 channel:2 user:111222")
	if !ok || cmd.Kind != "ton" || cmd.Nanoton != 1_000_500_000 {
		t.Fatalf("cmd = %+v ok=%v", cmd, ok)
	}
	if cmd.Recipient.Peer != (domain.Peer{Type: domain.PeerTypeChannel, ID: 2}) ||
		cmd.Sender.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 111222}) {
		t.Fatalf("peers = %+v/%+v", cmd.Recipient, cmd.Sender)
	}
	// Раунд 61: голый числовой id — пользователь; sender me запрещён.
	cmd, ok = parseServiceAccountCommand("/stars 100 200300")
	if !ok || cmd.Recipient.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 200300}) {
		t.Fatalf("bare id recipient: cmd = %+v ok=%v", cmd, ok)
	}
	if _, ok = parseServiceAccountCommand("/premium 3 me me"); ok {
		t.Fatalf("sender me must be rejected")
	}
}

func TestParseServiceAccountCommandRejectsGarbage(t *testing.T) {
	bad := []string{
		"",
		"hello",
		"/stars",
		"/stars 500",
		"/stars 500 me extra extra2",
		"/stars 0 me",
		"/stars 500 user:0",
		"/ton 0.0000001 me",
		"/ton abc me",
		"/premium 121 me",
		"/premium 3 me me",
		"/gift 5 me",
		"/stars 500 chat:3",
	}
	for _, text := range bad {
		if cmd, ok := parseServiceAccountCommand(text); ok {
			t.Fatalf("parse(%q) = %+v, want reject", text, cmd)
		}
	}
}

func TestParseServiceAccountTonAmount(t *testing.T) {
	if got, ok := parseServiceAccountTonAmount("1.0005"); !ok || got != 1_000_500_000 {
		t.Fatalf("1.0005 TON = %d ok=%v", got, ok)
	}
	if got, ok := parseServiceAccountTonAmount("0.000001"); !ok || got != 1_000 {
		t.Fatalf("0.000001 TON = %d ok=%v", got, ok)
	}
	if _, ok := parseServiceAccountTonAmount("0.0000000001"); ok {
		t.Fatalf("sub-nanoton accepted") // 0.1 нанотона — не целое
	}
	if _, ok := parseServiceAccountTonAmount("-1"); ok {
		t.Fatalf("negative accepted")
	}
}
