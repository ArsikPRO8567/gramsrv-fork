package rpc

import (
	"context"
	"errors"
	"fmt"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Раунд 65: peer-to-peer login program (smsjobs) — участники с номера своего
// телефона отправляют коды подтверждения другим пользователям (smsJob#e6a1eeb8)
// и за заполнение счётчика отправленных смс получают премиум-подписку
// гифткодом от сервисного аккаунта. Документация методов:
// https://corefork.telegram.org/methods#working-with-sms-jobs.
//
// Право участия гейтится флагом users.smsjobs_available (миграция 0216):
// без флага isEligibleToJoin/join отвечают NOT_ELIGIBLE; методы подключённого
// участника (leave/updateSettings/getStatus) при отсутствии участия —
// NOT_JOINED. Механика работает без реальной сим-карты: задания создаются
// при выдаче кода подтверждения (auth.sendCode), счётчик заполняется
// завершением заданий (smsjobs.finishJob) и командой сервисных аккаунтов
// /smsjob add (см. smsjob_command.go).
//
// Раунд 67: параметры счётчика — из .env (TELESRV_SMSJOBS_REQUIRED_SMS /
// TELESRV_SMSJOBS_REWARD_MONTHS / TELESRV_SMSJOBS_DAILY_LIMIT); они же
// определяют числа на экранах клиента (eligibleToJoin.monthly_sent_sms —
// экран подключения, status.recent_remains — экран статистики). Награда —
// гифткод с ценой TON/$ (как у персональных гифткодов /premium, раунд 65);
// /smsjob add выпускает задания-записи истории смс (Y-land, «+42») и
// пушит их участнику updateSmsJob. Методов истории смс в TL-схеме нет
// (схема layer 233: только 7 методов smsjobs.*) — история строится
// клиентом из заданий (updateSmsJob + smsjobs.getSmsJob).

func smsJobsNotEligibleForbiddenErr() error { return tgerr.New(403, "NOT_ELIGIBLE") }
func smsJobsNotEligibleJoinErr() error      { return tgerr.New(400, "NOT_ELIGIBLE") }
func smsJobsNotJoinedErr() error            { return tgerr.New(400, "NOT_JOINED") }
func smsJobIDInvalidErr() error             { return tgerr.New(400, "SMSJOB_ID_INVALID") }

// smsJobsEligibility читает флаг users.smsjobs_available автора запроса.
func (r *Router) smsJobsEligibility(ctx context.Context, userID int64) (bool, error) {
	if r.deps.SMSJobs == nil {
		return false, internalErr()
	}
	eligible, err := r.deps.SMSJobs.Eligible(ctx, userID)
	if err != nil {
		return false, internalErr()
	}
	return eligible, nil
}

// onSMSJobsIsEligibleToJoin проверяет доступность участия
// (smsjobs.isEligibleToJoin#edc39d0 = smsjobs.EligibilityToJoin).
// Неэлегибельным — 403 NOT_ELIGIBLE.
func (r *Router) onSMSJobsIsEligibleToJoin(ctx context.Context, _ *tg.SMSJobsIsEligibleToJoinRequest) (*tg.SMSJobsEligibleToJoin, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if userID == 0 {
		return nil, peerIDInvalidErr()
	}
	eligible, err := r.smsJobsEligibility(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, smsJobsNotEligibleForbiddenErr()
	}
	return &tg.SMSJobsEligibleToJoin{
		TermsURL: domain.SMSJobsTermsURL,
		// Раунд 67: экран подключения показывает целевое число смс —
		// необходимое кол-во счётчика из .env (прежде жёсткая оценка
		// дневного лимита × 30 рисовала клиенту 1500 вместо 10).
		MonthlySentSMS: r.smsJobsRequiredDefault(),
	}, nil
}

// onSMSJobsJoin включает участие (smsjobs.join#a74ece2d = Bool).
// Неэлегибельным — 400 NOT_ELIGIBLE; повторный join идемпотентен.
func (r *Router) onSMSJobsJoin(ctx context.Context, _ *tg.SMSJobsJoinRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if userID == 0 {
		return false, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return false, internalErr()
	}
	eligible, err := r.smsJobsEligibility(ctx, userID)
	if err != nil {
		return false, err
	}
	if !eligible {
		return false, smsJobsNotEligibleJoinErr()
	}
	if _, err := r.deps.SMSJobs.Join(ctx, userID, r.smsJobsRequiredDefault(),
		r.smsJobsRewardMonthsDefault(), int(r.clock.Now().Unix())); err != nil {
		return false, internalErr()
	}
	return true, nil
}

// onSMSJobsLeave выключает участие (smsjobs.leave#9898ad73 = Bool).
// Не участник — 400 NOT_JOINED.
func (r *Router) onSMSJobsLeave(ctx context.Context, _ *tg.SMSJobsLeaveRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if userID == 0 {
		return false, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return false, internalErr()
	}
	if err := r.deps.SMSJobs.Leave(ctx, userID); err != nil {
		if errors.Is(err, domain.ErrSMSJobsNotJoined) {
			return false, smsJobsNotJoinedErr()
		}
		return false, internalErr()
	}
	return true, nil
}

// onSMSJobsUpdateSettings правит настройки задания
// (smsjobs.updateSettings#93fa0bf flags:# allow_international:flags.0?true = Bool).
// Не участник — 400 NOT_JOINED.
func (r *Router) onSMSJobsUpdateSettings(ctx context.Context, req *tg.SMSJobsUpdateSettingsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if userID == 0 {
		return false, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return false, internalErr()
	}
	// Не участник — NOT_JOINED даже без allow_international.
	if _, found, err := r.deps.SMSJobs.State(ctx, userID); err != nil {
		return false, internalErr()
	} else if !found {
		return false, smsJobsNotJoinedErr()
	}
	if req.Flags.Has(0) && req.AllowInternational {
		if err := r.deps.SMSJobs.UpdateSettings(ctx, userID); err != nil {
			return false, internalErr()
		}
	}
	return true, nil
}

// onSMSJobsGetStatus возвращает статус участника
// (smsjobs.getStatus#10a698e8 = smsjobs.Status). Не участник — 400 NOT_JOINED.
// Дневное окно пересчитывается на лету (recent_sent/recent_since/recent_remains);
// last_gift_slug (flags.1) выставляется при наличии последней награды.
func (r *Router) onSMSJobsGetStatus(ctx context.Context, _ *tg.SMSJobsGetStatusRequest) (*tg.SMSJobsStatus, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if userID == 0 {
		return nil, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return nil, internalErr()
	}
	state, found, err := r.deps.SMSJobs.State(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || !state.Joined {
		return nil, smsJobsNotJoinedErr()
	}
	now := int(r.clock.Now().Unix())
	// Раунд 67: дневной лимит — из .env (TELESRV_SMSJOBS_DAILY_LIMIT);
	// 0 — лимит равен необходимому кол-ву смс счётчика участника, тогда
	// recent_remains на экране статистики показывает остаток до цели
	// (прежде жёсткий лимит 50 рисовал клиенту «50»).
	daily := state.RequiredSMS
	if daily <= 0 {
		daily = r.smsJobsRequiredDefault()
	}
	if r.cfg.SMSJobsDailyLimit > 0 {
		daily = r.cfg.SMSJobsDailyLimit
	}
	out := &tg.SMSJobsStatus{
		RecentSent:    domain.SMSJobsRecentSentFor(state, now),
		RecentSince:   domain.SMSJobsRecentSinceFor(state, now),
		RecentRemains: domain.SMSJobsRecentRemainsFor(state, daily, now),
		TotalSent:     state.CounterSent,
		TotalSince:    state.CounterSince,
		TermsURL:      domain.SMSJobsTermsURL,
	}
	if state.AllowInternational {
		out.SetAllowInternational(true)
	}
	if state.LastGiftSlug != "" {
		out.SetLastGiftSlug(state.LastGiftSlug)
	}
	return out, nil
}

// onSMSJobsGetSmsJob возвращает задание участника
// (smsjobs.getSmsJob#778d902f job_id:string = SmsJob). Чужой или неизвестный
// id — 400 SMSJOB_ID_INVALID.
func (r *Router) onSMSJobsGetSmsJob(ctx context.Context, req *tg.SMSJobsGetSMSJobRequest) (*tg.SMSJob, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if userID == 0 {
		return nil, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return nil, internalErr()
	}
	if req.JobID == "" || len(req.JobID) > domain.MaxSMSJobIDLength {
		return nil, smsJobIDInvalidErr()
	}
	job, found, err := r.deps.SMSJobs.Job(ctx, userID, req.JobID)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return nil, smsJobIDInvalidErr()
	}
	return &tg.SMSJob{
		JobID:       job.ID,
		PhoneNumber: job.PhoneNumber,
		Text:        job.Text,
	}, nil
}

// onSMSJobsFinishJob завершает задание
// (smsjobs.finishJob#4f1ebf24 flags:# job_id:string error:flags.0?string = Bool).
// Завершённое без ошибки задание увеличивает счётчик участника на 1
// (заполнение счётчика — гифткод премиум-подписки от сервисного аккаунта,
// см. grantSMSJobsReward); задание с ошибкой (flags.0 error) помечается
// failed без счётчика. Чужой или неизвестный id — 400 SMSJOB_ID_INVALID;
// повторное завершение — идемпотентный true.
func (r *Router) onSMSJobsFinishJob(ctx context.Context, req *tg.SMSJobsFinishJobRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if userID == 0 {
		return false, peerIDInvalidErr()
	}
	if r.deps.SMSJobs == nil {
		return false, internalErr()
	}
	if req.JobID == "" || len(req.JobID) > domain.MaxSMSJobIDLength {
		return false, smsJobIDInvalidErr()
	}
	jobErr := ""
	if req.Flags.Has(0) {
		jobErr = req.Error
	}
	job, found, err := r.deps.SMSJobs.FinishJob(ctx, userID, req.JobID, jobErr, int(r.clock.Now().Unix()))
	if err != nil {
		return false, internalErr()
	}
	if !found {
		return false, smsJobIDInvalidErr()
	}
	if job.Status == domain.SMSJobStatusFinished {
		if err := r.grantSMSJobsReward(ctx, userID); err != nil {
			return false, internalErr()
		}
	}
	return true, nil
}

// registerSMSJobs — раунд 65: методы peer-to-peer login program
// (https://corefork.telegram.org/methods#working-with-sms-jobs).
func (r *Router) registerSMSJobs(d *tlprofile.Dispatcher) {
	registerRPC[*tg.SMSJobsIsEligibleToJoinRequest](d, tlprofile.SemanticMethodSMSJobsIsEligibleToJoin, func(ctx context.Context, req *tg.SMSJobsIsEligibleToJoinRequest) (any, error) {
		return r.onSMSJobsIsEligibleToJoin(ctx, req)
	})
	registerRPC[*tg.SMSJobsJoinRequest](d, tlprofile.SemanticMethodSMSJobsJoin, func(ctx context.Context, req *tg.SMSJobsJoinRequest) (any, error) {
		return r.onSMSJobsJoin(ctx, req)
	})
	registerRPC[*tg.SMSJobsLeaveRequest](d, tlprofile.SemanticMethodSMSJobsLeave, func(ctx context.Context, req *tg.SMSJobsLeaveRequest) (any, error) {
		return r.onSMSJobsLeave(ctx, req)
	})
	registerRPC[*tg.SMSJobsUpdateSettingsRequest](d, tlprofile.SemanticMethodSMSJobsUpdateSettings, func(ctx context.Context, req *tg.SMSJobsUpdateSettingsRequest) (any, error) {
		return r.onSMSJobsUpdateSettings(ctx, req)
	})
	registerRPC[*tg.SMSJobsGetStatusRequest](d, tlprofile.SemanticMethodSMSJobsGetStatus, func(ctx context.Context, req *tg.SMSJobsGetStatusRequest) (any, error) {
		return r.onSMSJobsGetStatus(ctx, req)
	})
	registerRPC[*tg.SMSJobsGetSMSJobRequest](d, tlprofile.SemanticMethodSMSJobsGetSMSJob, func(ctx context.Context, req *tg.SMSJobsGetSMSJobRequest) (any, error) {
		return r.onSMSJobsGetSmsJob(ctx, req)
	})
	registerRPC[*tg.SMSJobsFinishJobRequest](d, tlprofile.SemanticMethodSMSJobsFinishJob, func(ctx context.Context, req *tg.SMSJobsFinishJobRequest) (any, error) {
		return r.onSMSJobsFinishJob(ctx, req)
	})
}

// smsJobsRequiredDefault — необходимое кол-во смс счётчика из конфига
// (раунд 67, TELESRV_SMSJOBS_REQUIRED_SMS; <=0 — доменный дефолт).
func (r *Router) smsJobsRequiredDefault() int {
	if r.cfg.SMSJobsRequiredSMS > 0 {
		return r.cfg.SMSJobsRequiredSMS
	}
	return domain.SMSJobDefaultRequired
}

// smsJobsRewardMonthsDefault — месяцы премиум-подписки в награду из
// конфига (раунд 67, TELESRV_SMSJOBS_REWARD_MONTHS; <=0 — доменный дефолт).
func (r *Router) smsJobsRewardMonthsDefault() int {
	if r.cfg.SMSJobsRewardMonths > 0 {
		return r.cfg.SMSJobsRewardMonths
	}
	return domain.SMSJobDefaultRewardMonths
}

// grantSMSJobsReward — выдача награды за заполненный счётчик участника
// (раунд 65; раунд 67 — сообщение с ценой TON/$): премиум-подписка в виде
// гифткода от сервисного аккаунта 777000 — messageActionGiftCode со сроком,
// слагом и ценой (currency/amount + crypto-пара TON, как у персональных
// гифткодов /premium), без via_giveaway/boost_peer; активация —
// payments.applyGiftCode. Выдача однопобедная: ClaimReward
// захватывает право выдачи, при ошибке ReleaseReward откатывает claim
// (счётчик остаётся заполненным — следующая попытка повторит выдачу);
// после успешной отправки CompleteReward сбрасывает счётчик и записывает слаг.
func (r *Router) grantSMSJobsReward(ctx context.Context, targetUserID int64) error {
	if r.deps.SMSJobs == nil {
		return nil
	}
	state, claimed, err := r.deps.SMSJobs.ClaimReward(ctx, targetUserID)
	if err != nil {
		return err
	}
	if !claimed {
		// Награда уже выдаётся или счётчик не заполнен.
		return nil
	}
	if r.deps.Premium == nil {
		// Наградный сервис не подключён (изолированные тестовые роутеры):
		// откатываем claim — счётчик остаётся заполненным.
		_ = r.deps.SMSJobs.ReleaseReward(ctx, targetUserID)
		return nil
	}
	release := func(cause error) error {
		if relErr := r.deps.SMSJobs.ReleaseReward(ctx, targetUserID); relErr != nil {
			r.log.Warn("smsjobs reward release failed",
				append(r.contextLogFields(ctx),
					zap.Int64("user_id", targetUserID), zap.Error(relErr))...)
		}
		return cause
	}
	months := state.RewardMonths
	if months <= 0 {
		months = r.smsJobsRewardMonthsDefault()
	}
	now := int(r.clock.Now().Unix())
	durationDays := months * 30
	// Раунд 67: цена в сообщении награды — как у персональных гифткодов
	// /premium (раунд 65): клиент рисует «гифткод + цена TON/$»; без
	// currency/amount/crypto-пары сообщение рисовалось пустым пузырём.
	priceStars := int64(premiumCmdFallbackStarsPerMonth) * int64(months)
	if plan, planErr := r.deps.Premium.Plan(ctx, months); planErr == nil {
		if plan.DurationDays > 0 {
			durationDays = plan.DurationDays
		}
		if plan.AmountStars > 0 {
			priceStars = plan.AmountStars
		}
	}
	nanoton := domain.PremiumGiftTonNanoton(priceStars)
	commandKey := fmt.Sprintf("smsjobreward:%d:%d", targetUserID, state.CounterSince)
	code, err := r.deps.Premium.CreateGiftCode(ctx, domain.PremiumGiftCodeCreateRequest{
		Months: months, DurationDays: durationDays, CreatedBy: targetUserID,
		ActorUserID: targetUserID, Date: now, CommandKey: commandKey,
		Reason: "smsjobs counter reward",
		// От сервисного аккаунта (777000) участнику программы.
		FromPeerType: domain.PremiumPeerUser, FromPeerID: domain.OfficialSystemUserID,
		ToPeerType: domain.PremiumPeerUser, ToPeerID: targetUserID,
		AsPrize: false,
	})
	if err != nil {
		return release(err)
	}
	if r.deps.Messages != nil {
		// «Без таблицы с информацией» — без via_giveaway/boost_peer
		// (не приз канала), но с ценой: клиент рисует гифткод с «n TON (~ n $)».
		if _, err := r.deps.Messages.SendPrivateText(ctx, domain.OfficialSystemUserID, domain.SendPrivateTextRequest{
			SenderUserID:    domain.OfficialSystemUserID,
			RecipientUserID: targetUserID,
			RandomID:        serviceCommandRandomID(),
			Date:            now,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
				ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftCode,
					GiftCode: &domain.MessageGiftCodeAction{
						Days:           durationDays,
						Slug:           code.Slug,
						Currency:       "USD",
						Amount:         domain.GiftTonUsdCents(nanoton),
						CryptoCurrency: "TON",
						CryptoAmount:   nanoton,
					}}},
		}); err != nil {
			return release(err)
		}
	}
	return r.deps.SMSJobs.CompleteReward(ctx, targetUserID, code.Slug, now)
}

// maybeDispatchSMSJobForLoginCode — раунд 65: механика без реальной сим-карты.
// После успешной выдачи кода подтверждения на телефон (auth.sendCode) задание
// smsJob#e6a1eeb8 уходит произвольному подключившемуся участнику (кроме
// владельца номера): участник отправляет смс с номера своего телефона и
// завершает задание (smsjobs.finishJob), увеличивая счётчик. Участнику
// приходит updateSmsJob#f16269d4 с job_id (детали — smsjobs.getSmsJob).
func (r *Router) maybeDispatchSMSJobForLoginCode(ctx context.Context, phone, hash string) {
	if r.deps.SMSJobs == nil || r.deps.Codes == nil {
		return
	}
	rec, found, err := r.deps.Codes.Get(ctx, hash)
	if err != nil || !found || rec.Code == "" {
		return
	}
	// Задание — только для кодов, доставляемых на телефон (phone/sms);
	// email-коды участнику отправлять не требуется.
	if rec.Channel != store.PhoneCodeChannelPhone && rec.Channel != store.PhoneCodeChannelSMS {
		return
	}
	job, created, err := r.deps.SMSJobs.CreateLoginCodeJob(ctx, rec.Phone, smsJobLoginCodeText(rec.Code), int(r.clock.Now().Unix()))
	if err != nil {
		r.log.Warn("smsjobs login code job creation failed",
			append(r.contextLogFields(ctx), zap.Error(err))...)
		return
	}
	if !created || job == nil {
		return
	}
	r.pushUserUpdates(ctx, job.UserID, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateSMSJob{JobID: job.ID}},
		Date:    job.CreatedAt,
	})
}

// smsJobLoginCodeText — текст смс с кодом подтверждения (формат продуктивных
// сообщений Telegram).
func smsJobLoginCodeText(code string) string {
	return fmt.Sprintf("Telegram code: %s. Do not give this code to anyone, even if they say they are from Telegram!", code)
}
