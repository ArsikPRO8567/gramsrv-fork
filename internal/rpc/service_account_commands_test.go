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
        // Раунд 61: голый числовой id — пользователь. Раунд 62: «me» в поле
        // отправителя разрешён — выдача от имени автора команды.
        cmd, ok = parseServiceAccountCommand("/stars 100 200300")
        if !ok || cmd.Recipient.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 200300}) {
                t.Fatalf("bare id recipient: cmd = %+v ok=%v", cmd, ok)
        }
        cmd, ok = parseServiceAccountCommand("/premium 3 me me")
        if !ok || !cmd.Recipient.Me || !cmd.Sender.Me {
                t.Fatalf("sender me must be accepted (round 62): cmd = %+v ok=%v", cmd, ok)
        }
        // Раунд 62: named-флаги is_giftcode/as_prize в формате имя:значение.
        cmd, ok = parseServiceAccountCommand("/premium 12 user:100100 is_giftcode:false as_prize:true")
        if !ok || cmd.Months != 12 || !cmd.IsGiftcode || !cmd.AsPrize {
                t.Fatalf("as_prize flags: cmd = %+v ok=%v", cmd, ok)
        }
        cmd, ok = parseServiceAccountCommand("/premium 6 @alice as_prize:false is_giftcode:true user:111222")
        if !ok || cmd.Months != 6 || !cmd.IsGiftcode || cmd.AsPrize ||
                cmd.Recipient.Username != "alice" || cmd.Sender.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 111222}) {
                t.Fatalf("mixed flags order: cmd = %+v ok=%v", cmd, ok)
        }
        // Раунд 62: 2 обязательных аргумента — отправитель опционален.
        cmd, ok = parseServiceAccountCommand("/premium 7 @bob")
        if !ok || cmd.Months != 7 || cmd.Recipient.Username != "bob" || cmd.Sender.Peer.ID != 0 {
                t.Fatalf("two mandatory args only: cmd = %+v ok=%v", cmd, ok)
        }
        // as_prize принудительно включает гифткод (is_giftcode игнорируется).
        cmd, ok = parseServiceAccountCommand("/premium 12 me as_prize:true")
        if !ok || !cmd.AsPrize || !cmd.IsGiftcode {
                t.Fatalf("as_prize forces giftcode: cmd = %+v ok=%v", cmd, ok)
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
                "/gift 5 me",
                "/stars 500 chat:3",
                "/premium 3 me is_giftcode:yes",   // неизвестное значение флага
                "/premium 3 me unknown_flag:true", // неизвестный флаг → это username с «:» — отбраковка
                "/stars 500 me is_giftcode:true",  // флаги только для premium
                "/ton 1 me as_prize:true",         // флаги только для premium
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
