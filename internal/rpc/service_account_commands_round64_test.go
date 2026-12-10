package rpc

import (
	"testing"

	"telesrv/internal/domain"
)

// Round 64: канал в поле отправителя /premium — валидный ref (пира уходит
// в данные гифткода); as_prize по-прежнему форсирует is_giftcode.
func TestParseServiceAccountRound64ChannelSender(t *testing.T) {
	cmd, ok := parseServiceAccountCommand("/premium 3 user:100 channel:2 as_prize:true")
	if !ok {
		t.Fatalf("channel sender + as_prize must parse")
	}
	if !cmd.AsPrize || !cmd.IsGiftcode {
		t.Fatalf("as_prize must force is_giftcode: %+v", cmd)
	}
	if cmd.Sender.Peer.Type != domain.PeerTypeChannel || cmd.Sender.Peer.ID != 2 {
		t.Fatalf("sender = %+v, want channel:2", cmd.Sender)
	}
	if cmd.Recipient.Peer.Type != domain.PeerTypeUser || cmd.Recipient.Peer.ID != 100 {
		t.Fatalf("recipient = %+v, want user:100", cmd.Recipient)
	}

	cmd, ok = parseServiceAccountCommand("/premium 5 user:100 channel:7 is_giftcode:true")
	if !ok || cmd.Sender.Peer.Type != domain.PeerTypeChannel || cmd.Sender.Peer.ID != 7 {
		t.Fatalf("channel sender with is_giftcode must parse: ok=%v cmd=%+v", ok, cmd)
	}

	// Обычный канал-получатель для is_giftcode валиден на уровне разбора
	// (пира «Кому» уходит в данные гифткода).
	cmd, ok = parseServiceAccountCommand("/premium 3 channel:9 is_giftcode:true")
	if !ok || cmd.Recipient.Peer.Type != domain.PeerTypeChannel {
		t.Fatalf("channel recipient for giftcode must parse: ok=%v cmd=%+v", ok, cmd)
	}
}

// giftPeerTypeOf проецирует domain.Peer в тип пира гифткода.
func TestGiftPeerTypeOf(t *testing.T) {
	if giftPeerTypeOf(domain.Peer{Type: domain.PeerTypeChannel, ID: 5}) != domain.PremiumPeerChannel {
		t.Fatalf("channel peer must project to PremiumPeerChannel")
	}
	if giftPeerTypeOf(domain.Peer{Type: domain.PeerTypeUser, ID: 7}) != domain.PremiumPeerUser {
		t.Fatalf("user peer must project to PremiumPeerUser")
	}
}
