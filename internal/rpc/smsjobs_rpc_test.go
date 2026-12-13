package rpc

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// Раунд 65: peer-to-peer login program (smsjobs) — RPC-методы
// (https://corefork.telegram.org/methods#working-with-sms-jobs), механика
// без реальной сим-карты и команда сервисных аккаунтов /smsjob add.

func newSMSJobsFixture(t *testing.T) (*rpcChannelFixture, *memory.SMSJobStore, *appusers.Service) {
	t.Helper()
	userStore := memory.NewUserStore()
	channelStore := memory.NewChannelStore()
	usersService := appusers.NewService(userStore)
	smsStore := memory.NewSMSJobStore(userStore)
	f := &rpcChannelFixture{
		t:        t,
		ctx:      context.Background(),
		users:    userStore,
		channels: channelStore,
		router: New(Config{}, Deps{
			Users:          usersService,
			Factchecker:    usersService,
			Channels:       appchannels.NewService(channelStore),
			SMSJobs:        smsStore,
			GiftActorRules: userStore,
		}, zaptest.NewLogger(t), clock.System),
	}
	return f, smsStore, usersService
}

func TestSMSJobsMethodsFlow(t *testing.T) {
	f, smsStore, usersService := newSMSJobsFixture(t)
	r := f.router
	user := f.user(9131, "15550009131", "Participant")
	ctx := f.userCtx(user)

	// Без флага smsjobs_available: isEligibleToJoin → 403 NOT_ELIGIBLE,
	// join → 400 NOT_ELIGIBLE.
	_, err := r.onSMSJobsIsEligibleToJoin(ctx, &tg.SMSJobsIsEligibleToJoinRequest{})
	if err == nil || !strings.Contains(err.Error(), "NOT_ELIGIBLE") {
		t.Fatalf("isEligibleToJoin without flag err = %v, want NOT_ELIGIBLE", err)
	}
	_, err = r.onSMSJobsJoin(ctx, &tg.SMSJobsJoinRequest{})
	if err == nil || !strings.Contains(err.Error(), "NOT_ELIGIBLE") {
		t.Fatalf("join without flag err = %v, want NOT_ELIGIBLE", err)
	}

	// Оператор выдаёт флаг — программа доступна.
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	eligible, err := r.onSMSJobsIsEligibleToJoin(ctx, &tg.SMSJobsIsEligibleToJoinRequest{})
	if err != nil {
		t.Fatalf("isEligibleToJoin with flag: %v", err)
	}
	if eligible.TermsURL != domain.SMSJobsTermsURL || eligible.MonthlySentSMS <= 0 {
		t.Fatalf("eligibleToJoin = %+v, want terms url and monthly estimate", eligible)
	}

	// Статус до join — NOT_JOINED.
	_, err = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err == nil || !strings.Contains(err.Error(), "NOT_JOINED") {
		t.Fatalf("getStatus before join err = %v, want NOT_JOINED", err)
	}

	// join → участие включено; повторный join идемпотентен.
	if ok, err := r.onSMSJobsJoin(ctx, &tg.SMSJobsJoinRequest{}); err != nil || !ok {
		t.Fatalf("join = %v, %v", ok, err)
	}
	if ok, err := r.onSMSJobsJoin(ctx, &tg.SMSJobsJoinRequest{}); err != nil || !ok {
		t.Fatalf("re-join = %v, %v, want idempotent true", ok, err)
	}

	// Статус участника: пустые счётчики, полный дневной лимит.
	status, err := r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err != nil {
		t.Fatalf("getStatus after join: %v", err)
	}
	if status.TotalSent != 0 || status.RecentSent != 0 || status.RecentRemains != domain.SMSJobsRecentDailyLimit {
		t.Fatalf("status = %+v, want empty counters", status)
	}
	if status.TermsURL != domain.SMSJobsTermsURL {
		t.Fatalf("status terms url = %q", status.TermsURL)
	}
	if status.GetAllowInternational() {
		t.Fatalf("status allow_international = true, want false")
	}

	// updateSettings: не-флаговый запрос проходит без изменений настроек;
	// с флагом allow_international — настройка включается.
	if ok, err := r.onSMSJobsUpdateSettings(ctx, &tg.SMSJobsUpdateSettingsRequest{}); err != nil || !ok {
		t.Fatalf("updateSettings without flag = %v, %v", ok, err)
	}
	settingsReq := &tg.SMSJobsUpdateSettingsRequest{}
	settingsReq.SetAllowInternational(true)
	if ok, err := r.onSMSJobsUpdateSettings(ctx, settingsReq); err != nil || !ok {
		t.Fatalf("updateSettings allow_international = %v, %v", ok, err)
	}
	status, err = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err != nil || !status.GetAllowInternational() {
		t.Fatalf("status after updateSettings = %+v, %v, want allow_international", status, err)
	}

	// getSmsJob: неизвестный/чужой id — SMSJOB_ID_INVALID.
	_, err = r.onSMSJobsGetSmsJob(ctx, &tg.SMSJobsGetSMSJobRequest{JobID: "missing"})
	if err == nil || !strings.Contains(err.Error(), "SMSJOB_ID_INVALID") {
		t.Fatalf("getSmsJob unknown err = %v, want SMSJOB_ID_INVALID", err)
	}
	_, err = r.onSMSJobsFinishJob(ctx, &tg.SMSJobsFinishJobRequest{JobID: "missing"})
	if err == nil || !strings.Contains(err.Error(), "SMSJOB_ID_INVALID") {
		t.Fatalf("finishJob unknown err = %v, want SMSJOB_ID_INVALID", err)
	}

	// Механика без сим-карты: код подтверждения на чужой номер уходит
	// заданием подключившемуся участнику (сам себе — нет).
	other := f.user(9132, "15550009132", "Other")
	job, created, err := smsStore.CreateLoginCodeJob(context.Background(), other.Phone, smsJobLoginCodeText("12345"), 1800000000)
	if err != nil || !created || job == nil {
		t.Fatalf("create login code job = %+v, %v, %v", job, created, err)
	}
	got, err := r.onSMSJobsGetSmsJob(ctx, &tg.SMSJobsGetSMSJobRequest{JobID: job.ID})
	if err != nil || got.JobID != job.ID || got.PhoneNumber != other.Phone || !strings.Contains(got.Text, "12345") {
		t.Fatalf("getSmsJob = %+v, %v", got, err)
	}
	// Задание владельцу номера не создаётся (участник не шлёт смс себе).
	selfJob, selfCreated, err := smsStore.CreateLoginCodeJob(context.Background(), user.Phone, smsJobLoginCodeText("67890"), 1800000000)
	if err != nil {
		t.Fatalf("create self job: %v", err)
	}
	if selfCreated && selfJob.UserID == user.ID {
		t.Fatalf("self job must not be created for owner: %+v", selfJob)
	}

	// finishJob → счётчик +1; повторное завершение идемпотентно.
	if ok, err := r.onSMSJobsFinishJob(ctx, &tg.SMSJobsFinishJobRequest{JobID: job.ID}); err != nil || !ok {
		t.Fatalf("finishJob = %v, %v", ok, err)
	}
	status, err = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err != nil || status.TotalSent != 1 || status.RecentSent != 1 {
		t.Fatalf("status after finish = %+v, %v, want counters +1", status, err)
	}
	if ok, err := r.onSMSJobsFinishJob(ctx, &tg.SMSJobsFinishJobRequest{JobID: job.ID}); err != nil || !ok {
		t.Fatalf("re-finishJob = %v, %v, want idempotent true", ok, err)
	}
	status, _ = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if status.TotalSent != 1 {
		t.Fatalf("status after re-finish total_sent = %d, want 1", status.TotalSent)
	}

	// Задание с ошибкой — failed без счётчика.
	failedJob, failedCreated, err := smsStore.CreateLoginCodeJob(context.Background(), other.Phone, smsJobLoginCodeText("abcde"), 1800000000)
	if err != nil || !failedCreated {
		t.Fatalf("create failed-candidate job = %+v, %v, %v", failedJob, failedCreated, err)
	}
	finishReq := &tg.SMSJobsFinishJobRequest{JobID: failedJob.ID}
	finishReq.SetError("simulated send failure")
	if ok, err := r.onSMSJobsFinishJob(ctx, finishReq); err != nil || !ok {
		t.Fatalf("finishJob with error = %v, %v", ok, err)
	}
	status, _ = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if status.TotalSent != 1 {
		t.Fatalf("status after failed job total_sent = %d, want 1", status.TotalSent)
	}

	// leave — участие выключено, методы статуса снова NOT_JOINED.
	if ok, err := r.onSMSJobsLeave(ctx, &tg.SMSJobsLeaveRequest{}); err != nil || !ok {
		t.Fatalf("leave = %v, %v", ok, err)
	}
	_, err = r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err == nil || !strings.Contains(err.Error(), "NOT_JOINED") {
		t.Fatalf("getStatus after leave err = %v, want NOT_JOINED", err)
	}
	// Повторный leave — тоже NOT_JOINED.
	_, err = r.onSMSJobsLeave(ctx, &tg.SMSJobsLeaveRequest{})
	if err == nil || !strings.Contains(err.Error(), "NOT_JOINED") {
		t.Fatalf("re-leave err = %v, want NOT_JOINED", err)
	}
}

func TestSMSJobAddCommand(t *testing.T) {
	f, smsStore, usersService := newSMSJobsFixture(t)
	r := f.router
	// Разбор команды.
	cmd, ok := parseSMSJobAddCommand("/smsjob add user:123456 10")
	if !ok || cmd.Count != 10 || cmd.Target.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: 123456}) {
		t.Fatalf("parse /smsjob add = %+v, %v", cmd, ok)
	}
	for _, bad := range []string{
		"",
		"/smsjob add",
		"/smsjob add user:123",
		"/smsjob add user:123 10 extra",
		"/smsjob remove user:123 10",
		"/smsjob add channel:5 10",
		"/smsjob add user:123 0",
		"/smsjob add user:123 -3",
		"/smsjob add user:123 abc",
	} {
		if c, ok := parseSMSJobAddCommand(bad); ok {
			t.Fatalf("parse(%q) = %+v, want reject", bad, c)
		}
	}

	actor := f.user(9133, "15550009133", "Service Operator")
	target := f.user(9134, "15550009134", "Participant")
	if err := usersService.SetSMSJobsAvailable(context.Background(), target.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	if _, err := smsStore.Join(context.Background(), target.ID, 1800000000); err != nil {
		t.Fatalf("join target: %v", err)
	}

	// Не сервисный аккаунт — команда молча не выполняется.
	r.execServiceAccountSMSJobCommand(f.userCtx(actor), actor.ID, 1, "/smsjob add user:"+strconv.FormatInt(target.ID, 10)+" 10")
	state, found, err := smsStore.State(context.Background(), target.ID)
	if err != nil || !found || state.CounterSent != 0 {
		t.Fatalf("non-service actor add = %+v, %v, %v, want counter 0", state, found, err)
	}

	// Сервисный аккаунт — счётчик пополняется, ответ «Done» (Messages нет —
	// ответ пропускается), заполнение счётчика без Premium откатывает claim.
	if err := usersService.SetServiceAccount(context.Background(), actor.ID, true); err != nil {
		t.Fatalf("set service_account: %v", err)
	}
	r.execServiceAccountSMSJobCommand(f.userCtx(actor), actor.ID, 2, "/smsjob add user:"+strconv.FormatInt(target.ID, 10)+" 10")
	state, found, err = smsStore.State(context.Background(), target.ID)
	if err != nil || !found {
		t.Fatalf("state after service add = %+v, %v, %v", state, found, err)
	}
	if state.CounterSent != 10 {
		t.Fatalf("counter after /smsjob add = %d, want 10", state.CounterSent)
	}
	if state.RewardClaimed {
		t.Fatalf("reward_claimed = true without premium service, want released")
	}
	// Мусорный текст не выполняется.
	r.execServiceAccountSMSJobCommand(f.userCtx(actor), actor.ID, 3, "обычное сообщение")
	state2, _, _ := smsStore.State(context.Background(), target.ID)
	if state2.CounterSent != 10 {
		t.Fatalf("counter after garbage text = %d, want 10", state2.CounterSent)
	}
}
