package rpc

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Раунд 65: команда сервисных аккаунтов /smsjob add — пополнение счётчика
// отправленных смс участника peer-to-peer login program без реальной
// сим-карты (https://corefork.telegram.org/methods#working-with-sms-jobs).
//
// Формат (принимается в личных сообщениях к 777000, как и /premium|/stars|/ton):
//
//	/smsjob add {получатель} {количество отправленных смс к текущему счётчику}
//
//   - получатель — user:100100 | 100100 | @username | me (parseServiceAccountRef);
//     канал получателем не является — участник программы всегда пользователь;
//   - количество — целое 1..SMSJobMaxAddCount (например 10);
//   - команду могут использовать ТОЛЬКО сервисные аккаунты (флаг
//     service_account — issuerMayRunServiceCommand, как у /premium);
//   - в случае успеха сервисный аккаунт 777000 отвечает простым «Done»
//     в том же диалоге; при ошибке ответ не отправляется (тихое
//     исполнение, ошибки только в лог — как у /premium).
//
// При заполнении счётчика (counter_sent >= required_sms) сервисный аккаунт
// отправляет участнику премиум-подписку в виде гифткода с ценой TON/$
// (grantSMSJobsReward) и счётчик сбрасывается. Все параметры счётчика
// (необходимое кол-во смс, отправленное кол-во, длительность подписки
// в награду) хранятся на участнике в user_sms_jobs (миграция 0217) и
// задаются .env при подключении (раунд 67).
//
// Раунд 67: история смс — команда попутно выпускает участнику задания-
// записи истории (sms_jobs, служебные номера страны Y-land по коду +42,
// статус finished — их не требуется завершать) и пушит updateSmsJob;
// клиент показывает их в «Sent SMS History» (страна и статус). Метода
// истории в TL-схеме нет — клиент строит список из заданий
// (updateSmsJob + smsjobs.getSmsJob).

// smsJobCommand — разобранная команда /smsjob add.
type smsJobCommand struct {
	Target serviceAccountRef
	Count  int
}

// parseSMSJobAddCommand разбирает «/smsjob add {user} {count}»; ok=false —
// не команда (обычный текст), мусорные аргументы тоже дают ok=false, чтобы
// молча не реагировать.
func parseSMSJobAddCommand(text string) (*smsJobCommand, bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) != 4 {
		return nil, false
	}
	if !strings.EqualFold(fields[0], "/smsjob") || !strings.EqualFold(fields[1], "add") {
		return nil, false
	}
	target, ok := parseServiceAccountRef(fields[2], false)
	if !ok {
		return nil, false
	}
	count, err := strconv.Atoi(fields[3])
	if err != nil || count < 1 || count > domain.SMSJobMaxAddCount {
		return nil, false
	}
	return &smsJobCommand{Target: target, Count: count}, true
}

// execServiceAccountSMSJobCommand — точка входа команды из sendOutgoing
// (рядом с execServiceAccountCommand): разбирает «/smsjob add …», проверяет
// флаг service_account у автора, тихо исполняет и отвечает «Done».
func (r *Router) execServiceAccountSMSJobCommand(ctx context.Context, actorUserID, _ int64, text string) {
	cmd, ok := parseSMSJobAddCommand(text)
	if !ok {
		return
	}
	if !r.issuerMayRunServiceCommand(ctx, actorUserID) {
		return
	}
	if r.deps.SMSJobs == nil {
		r.logServiceCommandFailure(ctx, actorUserID, 0, "smsjob", fmt.Errorf("smsjobs dependency is not configured"))
		return
	}
	targetRef, err := r.resolveServiceAccountRef(ctx, actorUserID, cmd.Target)
	if err != nil {
		r.logServiceCommandFailure(ctx, actorUserID, 0, "smsjob", err)
		return
	}
	target := targetRef.Peer
	if targetRef.Me {
		target = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
	}
	if target.Type != domain.PeerTypeUser || target.ID <= 0 {
		r.logServiceCommandFailure(ctx, actorUserID, 0, "smsjob", fmt.Errorf("smsjob recipient must be a user"))
		return
	}
	now := int(r.clock.Now().Unix())
	// Параметры счётчика участника инициализируются при первом подключении
	// (smsjobs.join, значения .env); команда только добавляет отправленные смс.
	if _, err := r.deps.SMSJobs.AddCounter(ctx, target.ID, cmd.Count, now); err != nil {
		r.logServiceCommandFailure(ctx, actorUserID, 0, "smsjob", fmt.Errorf("add smsjob counter for %d: %w", target.ID, err))
		return
	}
	// Раунд 67: записи истории смс — выпускаем finished-задания с номерами
	// Y-land и пушим updateSmsJob (клиент строит из них «Sent SMS History»).
	// Потолок выдачи — SMSJobsMaxIssuedJobsPerAdd независимо от добавленного
	// к счётчику количества; сбой выдачи не ломает команду (счётчик уже
	// пополнен точным count).
	issued := cmd.Count
	if issued > domain.SMSJobsMaxIssuedJobsPerAdd {
		issued = domain.SMSJobsMaxIssuedJobsPerAdd
	}
	jobs, issueErr := r.deps.SMSJobs.IssueSentJobs(ctx, target.ID, issued, now)
	if issueErr != nil {
		r.logServiceCommandFailure(ctx, actorUserID, domain.OfficialSystemUserID, "smsjob", fmt.Errorf("issue sms jobs for %d: %w", target.ID, issueErr))
	} else if len(jobs) > 0 {
		jobUpdates := make([]tg.UpdateClass, 0, len(jobs))
		for _, job := range jobs {
			jobUpdates = append(jobUpdates, &tg.UpdateSMSJob{JobID: job.ID})
		}
		r.pushUserUpdates(ctx, target.ID, &tg.Updates{Updates: jobUpdates, Date: now})
	}
	// Успех — сервисный аккаунт отвечает простым «Done».
	r.replySMSJobCommandDone(ctx, actorUserID, now)
	// Заполнение счётчика — награда: гифткод премиум-подписки от сервисного
	// аккаунта и сброс счётчика (однопобедная выдача внутри grantSMSJobsReward).
	if err := r.grantSMSJobsReward(ctx, target.ID); err != nil {
		r.logServiceCommandFailure(ctx, actorUserID, domain.OfficialSystemUserID, "smsjob", fmt.Errorf("grant smsjobs reward to %d: %w", target.ID, err))
	}
}

// replySMSJobCommandDone — ответ сервисного аккаунта 777000 на успешную
// команду /smsjob add (простой текст «Done» в диалоге с автором команды).
func (r *Router) replySMSJobCommandDone(ctx context.Context, actorUserID int64, now int) {
	if r.deps.Messages == nil {
		return
	}
	if _, err := r.deps.Messages.SendPrivateText(ctx, domain.OfficialSystemUserID, domain.SendPrivateTextRequest{
		SenderUserID:    domain.OfficialSystemUserID,
		RecipientUserID: actorUserID,
		RandomID:        serviceCommandRandomID(),
		Date:            now,
		Message:         "Done",
	}); err != nil {
		r.log.Warn("smsjob command Done reply failed",
			append(r.contextLogFields(ctx),
				zap.Int64("actor_user_id", actorUserID), zap.Error(err))...)
	}
}
