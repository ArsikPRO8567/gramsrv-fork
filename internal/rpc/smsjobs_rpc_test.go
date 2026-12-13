package rpc

import (
	"context"
	"errors"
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
	return newSMSJobsFixtureWithConfig(t, Config{})
}

// newSMSJobsFixtureWithConfig — раунд 67: параметры программы приходят в
// роутер через rpc.Config (в проде — .env TELESRV_SMSJOBS_*).
func newSMSJobsFixtureWithConfig(t *testing.T, cfg Config) (*rpcChannelFixture, *memory.SMSJobStore, *appusers.Service) {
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
		router: New(cfg, Deps{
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
	// Раунд 67: экран подключения показывает целевое число смс —
	// необходимое кол-во счётчика (дефолт конфига — 10, прежде клиент
	// получал жёсткую оценку 1500).
	if eligible.TermsURL != domain.SMSJobsTermsURL || eligible.MonthlySentSMS != domain.SMSJobDefaultRequired {
		t.Fatalf("eligibleToJoin = %+v, want terms url and monthly = required sms", eligible)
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
	// Раунд 67: recent_remains — остаток дневного лимита; лимит по умолчанию
	// равен необходимому кол-ву смс (10), потому на пустом счётчике — 10
	// (прежде клиент получал жёсткий лимит 50).
	if status.TotalSent != 0 || status.RecentSent != 0 || status.RecentRemains != domain.SMSJobDefaultRequired {
		t.Fatalf("status = %+v, want empty counters and full target remainder", status)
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
	if _, err := smsStore.Join(context.Background(), target.ID, domain.SMSJobDefaultRequired, domain.SMSJobDefaultRewardMonths, 1800000000); err != nil {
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
	// Раунд 67: команда выпускает записи истории смс (finished-задания);
	// счётчик ими не двигается — повторный finishJob идемпотентен.
	issued := smsStore.AllJobs(target.ID)
	if len(issued) != 10 {
		t.Fatalf("issued history jobs = %d, want 10", len(issued))
	}
	for _, job := range issued {
		if !strings.HasPrefix(job.PhoneNumber, domain.SMSJobsServicePhonePrefix) {
			t.Fatalf("issued job phone = %q, want Y-land prefix %q", job.PhoneNumber, domain.SMSJobsServicePhonePrefix)
		}
		if job.Status != domain.SMSJobStatusFinished {
			t.Fatalf("issued job status = %q, want finished", job.Status)
		}
	}
	if ok, err := r.onSMSJobsFinishJob(f.userCtx(target), &tg.SMSJobsFinishJobRequest{JobID: issued[0].ID}); err != nil || !ok {
		t.Fatalf("finish issued job = %v, %v, want idempotent true", ok, err)
	}
	state3, _, _ := smsStore.State(context.Background(), target.ID)
	if state3.CounterSent != 10 {
		t.Fatalf("counter after re-finish of issued job = %d, want 10", state3.CounterSent)
	}
}

// TestSMSJobsConfigNumbers — раунд 67: числа на экранах клиента из конфига
// (.env TELESRV_SMSJOBS_*): экран подключения (monthly_sent_sms), экран
// статистики (recent_remains) и параметры счётчика нового участника;
// явный дневной лимит перекрывает производное от счётчика значение.
func TestSMSJobsConfigNumbers(t *testing.T) {
	f, smsStore, usersService := newSMSJobsFixtureWithConfig(t, Config{
		SMSJobsRequiredSMS:  15,
		SMSJobsRewardMonths: 5,
	})
	r := f.router
	user := f.user(9141, "15550009141", "Participant")
	ctx := f.userCtx(user)
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	eligible, err := r.onSMSJobsIsEligibleToJoin(ctx, &tg.SMSJobsIsEligibleToJoinRequest{})
	if err != nil || eligible.MonthlySentSMS != 15 {
		t.Fatalf("eligibleToJoin = %+v, %v, want monthly_sent_sms = 15", eligible, err)
	}
	if ok, err := r.onSMSJobsJoin(ctx, &tg.SMSJobsJoinRequest{}); err != nil || !ok {
		t.Fatalf("join = %v, %v", ok, err)
	}
	state, found, err := smsStore.State(context.Background(), user.ID)
	if err != nil || !found || state.RequiredSMS != 15 || state.RewardMonths != 5 {
		t.Fatalf("state = %+v, %v, %v, want required 15 reward 5", state, found, err)
	}
	status, err := r.onSMSJobsGetStatus(ctx, &tg.SMSJobsGetStatusRequest{})
	if err != nil || status.RecentRemains != 15 {
		t.Fatalf("status = %+v, %v, want recent_remains = 15 (daily limit = required)", status, err)
	}

	// Явный дневной лимит из конфига перекрывает значение счётчика.
	f2, _, usersService2 := newSMSJobsFixtureWithConfig(t, Config{
		SMSJobsRequiredSMS: 15,
		SMSJobsDailyLimit:  7,
	})
	user2 := f2.user(9143, "15550009143", "Limited")
	ctx2 := f2.userCtx(user2)
	if err := usersService2.SetSMSJobsAvailable(context.Background(), user2.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	if ok, err := f2.router.onSMSJobsJoin(ctx2, &tg.SMSJobsJoinRequest{}); err != nil || !ok {
		t.Fatalf("join = %v, %v", ok, err)
	}
	status, err = f2.router.onSMSJobsGetStatus(ctx2, &tg.SMSJobsGetStatusRequest{})
	if err != nil || status.RecentRemains != 7 {
		t.Fatalf("status = %+v, %v, want recent_remains = 7 (configured daily limit)", status, err)
	}
}

// TestSMSJobsIssueSentJobsHistory — раунд 67: записи истории смс
// (/smsjob add) — служебные номера Y-land («+42»), статус finished,
// текст — формат продуктивного смс с кодом; не-участнику — NOT_JOINED;
// записи доступны участнику через smsjobs.getSmsJob.
func TestSMSJobsIssueSentJobsHistory(t *testing.T) {
	f, smsStore, usersService := newSMSJobsFixture(t)
	user := f.user(9142, "15550009142", "Participant")
	if _, err := smsStore.IssueSentJobs(context.Background(), user.ID, 3, 1800000000); !errors.Is(err, domain.ErrSMSJobsNotJoined) {
		t.Fatalf("issue jobs without join err = %v, want ErrSMSJobsNotJoined", err)
	}
	if err := usersService.SetSMSJobsAvailable(context.Background(), user.ID, true); err != nil {
		t.Fatalf("set smsjobs_available: %v", err)
	}
	if _, err := smsStore.Join(context.Background(), user.ID, domain.SMSJobDefaultRequired, domain.SMSJobDefaultRewardMonths, 1800000000); err != nil {
		t.Fatalf("join: %v", err)
	}
	jobs, err := smsStore.IssueSentJobs(context.Background(), user.ID, 3, 1800000000)
	if err != nil || len(jobs) != 3 {
		t.Fatalf("issue jobs = %d, %v, want 3", len(jobs), err)
	}
	for _, job := range jobs {
		if !strings.HasPrefix(job.PhoneNumber, domain.SMSJobsServicePhonePrefix) {
			t.Fatalf("job phone = %q, want Y-land prefix %q", job.PhoneNumber, domain.SMSJobsServicePhonePrefix)
		}
		if len(job.PhoneNumber) != len(domain.SMSJobsServicePhonePrefix)+domain.SMSJobsServicePhoneDigits {
			t.Fatalf("job phone = %q, want %d digits after prefix", job.PhoneNumber, domain.SMSJobsServicePhoneDigits)
		}
		if job.Status != domain.SMSJobStatusFinished || job.FinishedAt != 1800000000 {
			t.Fatalf("job = %+v, want finished history record", job)
		}
		if !strings.Contains(job.Text, "Telegram code:") {
			t.Fatalf("job text = %q, want telegram code sms", job.Text)
		}
	}
	got, err := f.router.onSMSJobsGetSmsJob(f.userCtx(user), &tg.SMSJobsGetSMSJobRequest{JobID: jobs[0].ID})
	if err != nil || got.JobID != jobs[0].ID || got.PhoneNumber != jobs[0].PhoneNumber {
		t.Fatalf("getSmsJob issued = %+v, %v", got, err)
	}
}
