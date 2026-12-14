package rpc

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Раунд 68: команды заморозки аккаунтов сервисных аккаунтов 777000 —
// официальный вид управления ограничениями через спам-бот. Принимаются в
// личных сообщениях к 777000 (рядом с /premium|/stars|/ton, /smsjob add):
//
//	/freeze {user:123456} {unix-дата удаления аккаунта при бездействии} {URL-ссылка для апелляции}
//	/unfreeze {user:123456}
//
//   - команду могут использовать ТОЛЬКО сервисные аккаунты (флаг
//     service_account — issuerMayRunServiceCommand, как у /premium);
//   - цель — только пользователь или бот (user:100100 | 100100 |
//     @username; каналы не замораживаются);
//   - unix-дата — до 2147483647 (int32 граница app config) и строго в
//     будущем; повторная отправка /freeze обновляет параметры заморозки
//     (until/appeal_url по команде; настройки сессий/логина/значка
//     сохраняются прежними, если заморозка уже активна — первая заморозка
//     получает дефолт: сессии не сбрасываются, логин не блокируется,
//     значок показывается);
//   - URL апелляции — абсолютный http(s), ≤ 2048 байт;
//   - при успехе сервисный аккаунт 777000 отвечает простым «Done» в том
//     же диалоге (как у /smsjob add); при ошибке ответ не отправляется —
//     тихое исполнение, ошибки только в лог;
//   - /unfreeze возвращает аккаунту данные и возможность входа
//     (users.phone_number_banned снимается всегда), кастомная верификация
//     от другого бота возвращается сама (заморозка лишь подменяла
//     проекцию).
//
// Исполнение идёт через admin service ApplyAccountFreeze — та же
// операторская машинерия SetAccountFrozen (валидация, CommandMeta,
// побочные эффекты «сбросить сессии»/«заблокировать логин», уведомления
// account_freeze_notifications), rpc не дублирует логику.

// accountFreezeCommandRunner — admin service мост для команд (domain-типы
// без зависимости rpc от internal/admin).
type accountFreezeCommandRunner interface {
	ApplyAccountFreeze(ctx context.Context, freeze domain.AccountFreeze) (domain.AccountFreeze, error)
}

// freezeServiceCommand — разобранная команда /freeze или /unfreeze.
type freezeServiceCommand struct {
	Kind      string // "freeze" | "unfreeze"
	Target    serviceAccountRef
	UntilUnix int64  // только freeze
	AppealURL string // только freeze
}

// maxFreezeServiceCommandAppealURL совпадает с операторским лимитом
// admin maxFreezeAppealURLLength (панель и команды — один инвариант).
const maxFreezeServiceCommandAppealURL = 2048

// parseFreezeServiceCommand разбирает /freeze {user} {unix} {url} и
// /unfreeze {user}; ok=false — не команда (обычный текст), мусорные
// аргументы тоже дают ok=false, чтобы молча не реагировать.
func parseFreezeServiceCommand(text string) (*freezeServiceCommand, bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) < 2 {
		return nil, false
	}
	kind := strings.ToLower(fields[0])
	switch kind {
	case "/freeze":
		if len(fields) != 4 {
			return nil, false
		}
	case "/unfreeze":
		if len(fields) != 2 {
			return nil, false
		}
	default:
		return nil, false
	}
	target, ok := parseServiceAccountRef(fields[1], false)
	if !ok {
		return nil, false
	}
	cmd := &freezeServiceCommand{Kind: strings.TrimPrefix(kind, "/"), Target: target}
	if cmd.Kind == "unfreeze" {
		return cmd, true
	}
	until, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || until <= 0 || until > math.MaxInt32 {
		return nil, false
	}
	appeal := strings.TrimSpace(fields[3])
	if len(appeal) > maxFreezeServiceCommandAppealURL {
		return nil, false
	}
	parsed, err := url.ParseRequestURI(appeal)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, false
	}
	cmd.UntilUnix = until
	cmd.AppealURL = appeal
	return cmd, true
}

// execServiceAccountFreezeCommand — точка входа команды из sendOutgoing
// (рядом с execServiceAccountSMSJobCommand): разбирает /freeze|/unfreeze,
// проверяет флаг service_account у автора, исполняет через admin service и
// отвечает «Done». Ошибки не возвращаются наружу (ответ клиенту не
// отправляется по спецификации), только логируются. randomID
// идемпотентности: повторная отправка того же сообщения возвращает
// записанный результат команды вместо повторного исполнения; повторная
// команда /freeze новым сообщением обновляет параметры заморозки.
func (r *Router) execServiceAccountFreezeCommand(ctx context.Context, actorUserID, randomID int64, text string) {
	cmd, ok := parseFreezeServiceCommand(text)
	if !ok {
		return
	}
	if !r.issuerMayRunServiceCommand(ctx, actorUserID) {
		return
	}
	runner, ok := r.deps.AccountFreeze.(accountFreezeCommandRunner)
	if !ok {
		r.logFreezeServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, fmt.Errorf("account freeze runner is not configured"))
		return
	}
	targetRef, err := r.resolveServiceAccountRef(ctx, actorUserID, cmd.Target)
	if err != nil {
		r.logFreezeServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, err)
		return
	}
	target := targetRef.Peer
	if targetRef.Me {
		target = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
	}
	if target.Type != domain.PeerTypeUser || target.ID <= 0 {
		r.logFreezeServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, fmt.Errorf("freeze target must be a user or bot"))
		return
	}

	freeze := domain.AccountFreeze{
		UserID:    target.ID,
		Frozen:    cmd.Kind == "freeze",
		Actor:     fmt.Sprintf("service_account:%d", actorUserID),
		CommandID: fmt.Sprintf("777000cmd:%s:%d:%d:%d", cmd.Kind, actorUserID, target.ID, randomID),
	}
	if cmd.Kind == "freeze" {
		now := r.clock.Now().UTC()
		until := time.Unix(cmd.UntilUnix, 0).UTC()
		if !until.After(now) {
			r.logFreezeServiceCommandFailure(ctx, actorUserID, target.ID, cmd.Kind, fmt.Errorf("freeze_until must be in the future"))
			return
		}
		freeze.Until = until
		freeze.AppealURL = cmd.AppealURL
		// Дефолты первой заморозки; повторная заморозка сохраняет прежние
		// настройки сессий/логина/значка — команда обновляет только
		// until/appeal_url (панель меняет остальные параметры).
		freeze.ShowBadge = true
		if prev, found, err := r.deps.AccountFreeze.AccountFreeze(ctx, target.ID); err == nil && found && prev.Frozen {
			freeze.ResetSessions = prev.ResetSessions
			freeze.BlockPhoneLogin = prev.BlockPhoneLogin
			freeze.ShowBadge = prev.ShowBadge
		}
	}
	if _, err := runner.ApplyAccountFreeze(ctx, freeze); err != nil {
		r.logFreezeServiceCommandFailure(ctx, actorUserID, target.ID, cmd.Kind, err)
		return
	}
	// Успех — сервисный аккаунт отвечает простым «Done» (общий механизм
	// ответа 777000 команд /smsjob add).
	r.replySMSJobCommandDone(ctx, actorUserID, int(r.clock.Now().Unix()))
}

// logFreezeServiceCommandFailure — единый тихий лог отказа /freeze|/unfreeze.
func (r *Router) logFreezeServiceCommandFailure(ctx context.Context, actorUserID, targetUserID int64, kind string, err error) {
	r.log.Warn("777000 freeze command failed",
		append(r.contextLogFields(ctx),
			zap.Int64("actor_user_id", actorUserID),
			zap.Int64("target_user_id", targetUserID),
			zap.String("kind", kind),
			zap.Error(err))...)
}
