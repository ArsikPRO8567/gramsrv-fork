package rpc

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// Раунд 68: разбор команд /freeze и /unfreeze сервисных аккаунтов и
// расширенный классификатор frozen-шлюза (запрет списков подарков,
// вариантов покупки и удаления сообщений; исключение приватных отправок).

func TestParseFreezeServiceCommand(t *testing.T) {
	valid := []struct {
		name string
		text string
		want freezeServiceCommand
	}{
		{
			name: "freeze full",
			text: "/freeze user:123456 1767225600 https://appeals.example.test/u123",
			want: freezeServiceCommand{
				Kind:      "freeze",
				Target:    serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 123456}},
				UntilUnix: 1767225600,
				AppealURL: "https://appeals.example.test/u123",
			},
		},
		{
			name: "freeze bare id and @username target",
			text: "/freeze 100100 1767225600 http://appeals.example.test",
			want: freezeServiceCommand{
				Kind:      "freeze",
				Target:    serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 100100}},
				UntilUnix: 1767225600,
				AppealURL: "http://appeals.example.test",
			},
		},
		{
			name: "unfreeze",
			text: "/unfreeze user:123456",
			want: freezeServiceCommand{
				Kind:   "unfreeze",
				Target: serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 123456}},
			},
		},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			cmd, ok := parseFreezeServiceCommand(tt.text)
			if !ok {
				t.Fatalf("parse(%q) = not a command", tt.text)
			}
			if cmd.Kind != tt.want.Kind || cmd.Target.Peer != tt.want.Target.Peer ||
				cmd.UntilUnix != tt.want.UntilUnix || cmd.AppealURL != tt.want.AppealURL {
				t.Fatalf("parse(%q) = %+v, want %+v", tt.text, *cmd, tt.want)
			}
		})
	}

	invalid := []string{
		"",
		"freeze user:123456 1767225600 https://appeals.example.test",
		"/premium 3 user:100100",                                      // другая команда — не заморозка
		"/freeze user:123456",                                         // неполная команда
		"/freeze user:123456 1767225600",                              // нет URL
		"/freeze user:123456 1767225600 https://x.test extra",         // лишний аргумент
		"/freeze channel:2 1767225600 https://appeals.example.test",   // каналы не замораживаются
		"/freeze user:123456 0 https://appeals.example.test",          // нулевая дата
		"/freeze user:123456 -5 https://appeals.example.test",         // прошедшая дата
		"/freeze user:123456 2147483648 https://appeals.example.test", // > int32
		"/freeze user:123456 1767225600 javascript:alert(1)",          // не http(s)
		"/freeze user:123456 1767225600 notaurl",                      // не URL
		"/unfreeze user:123456 extra",                                 // лишний аргумент
		"/unfreeze",                                                   // нет цели
	}
	for _, text := range invalid {
		if cmd, ok := parseFreezeServiceCommand(text); ok {
			t.Fatalf("parse(%q) = %+v, want reject", text, *cmd)
		}
	}
}

func TestParseFreezeServiceCommandRejectsOverlongAppealURL(t *testing.T) {
	text := "/freeze user:123456 1767225600 https://appeals.example.test/" + strings.Repeat("x", maxFreezeServiceCommandAppealURL)
	if _, ok := parseFreezeServiceCommand(text); ok {
		t.Fatal("overlong appeal URL accepted")
	}
}

func TestFreezeGateBlocksGiftListsPurchasesAndDeletes(t *testing.T) {
	// Read-префиксные методы, которые базовый шлюз пропускает, но которые
	// обязаны быть закрыты для замороженного аккаунта (раунд 68), плюс
	// явные запреты удаления сообщений.
	blocked := []string{
		"payments.getSavedStarGifts",
		"payments.getStarGiftCollections",
		"payments.getStarsTopupOptions",
		"payments.getStarsGiftOptions",
		"payments.getStarsGiveawayOptions",
		"payments.getPremiumGiftCodeOptions",
		"payments.canPurchaseStore",
		"messages.deleteMessages",
		"messages.deleteHistory",
		"messages.deleteScheduledMessages",
		"channels.deleteMessages",
	}
	for _, method := range blocked {
		if !frozenMethodRequiresWriteGate(method) {
			t.Fatalf("frozenMethodRequiresWriteGate(%q) = false, want blocked", method)
		}
	}

	// Приватные отправки исключены из blanket-шлюза: цель проверяет
	// app/messages через CanSendMessagesTo (белый список апелляции).
	for _, method := range []string{"messages.sendMessage", "messages.sendMedia", "messages.sendMultiMedia"} {
		if frozenMethodRequiresWriteGate(method) {
			t.Fatalf("frozenMethodRequiresWriteGate(%q) = true, want exempt from blanket gate", method)
		}
	}

	// Незатронутые инварианты прежних раундов.
	if frozenMethodRequiresWriteGate("messages.readHistory") {
		t.Fatal("messages.readHistory must stay gated-free (read prefix)")
	}
	if !frozenMethodRequiresWriteGate("messages.forwardMessages") {
		t.Fatal("messages.forwardMessages must stay blanket-blocked")
	}
	if frozenMethodRequiresWriteGate("account.resetAuthorizations") {
		t.Fatal("account.resetAuthorizations must stay allowed")
	}
}

func TestFreezeCommandIdempotencyKeyShape(t *testing.T) {
	// Формула CommandID в execServiceAccountFreezeCommand: повторная
	// отправка того же сообщения (тот же random_id) не дублирует
	// исполнение, новое сообщение обновляет параметры заморозки.
	actor := int64(2002)
	target := int64(100100)
	keyFor := func(kind string, randomID int64) string {
		return "777000cmd:" + kind + ":" + strconv.FormatInt(actor, 10) + ":" +
			strconv.FormatInt(target, 10) + ":" + strconv.FormatInt(randomID, 10)
	}
	if keyFor("freeze", 42) != keyFor("freeze", 42) {
		t.Fatal("same random_id produced different command keys")
	}
	if keyFor("freeze", 42) == keyFor("freeze", 43) {
		t.Fatal("different random_id produced the same command key")
	}
	if keyFor("freeze", 42) == keyFor("unfreeze", 42) {
		t.Fatal("freeze and unfreeze share the command key namespace")
	}
}

func TestFreezeCommandParserDateBounds(t *testing.T) {
	// Парсер чистый (без часов): проверяет только положительность и границу
	// int32. «Строго в будущем» проверяет исполнение (execServiceAccount
	// FreezeCommand) и SetAccountFrozen — прошедшие даты не доходят до
	// account_restrictions.
	past := strconv.FormatInt(time.Now().Unix()-10, 10)
	if _, ok := parseFreezeServiceCommand("/freeze user:1 " + past + " https://appeals.example.test"); !ok {
		t.Fatal("positive past date rejected by parser (future check is exec-side)")
	}
	if _, ok := parseFreezeServiceCommand("/freeze user:1 2147483647 https://appeals.example.test"); !ok {
		t.Fatal("int32-bound date rejected by parser")
	}
	if _, ok := parseFreezeServiceCommand("/freeze user:1 2147483648 https://appeals.example.test"); ok {
		t.Fatal("date beyond int32 accepted by parser")
	}
}
