package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
)

// Раунд 65: peer-to-peer login program (smsjobs) — участники программы
// с номера своего телефона отправляют коды подтверждения другим
// пользователям (smsJob#e6a1eeb8) и за заполнение счётчика отправленных смс
// получают премиум-подписку гифткодом от сервисного аккаунта. Документация:
// https://corefork.telegram.org/methods#working-with-sms-jobs.
//
// Методы помечены в документации «official clients only» — на сервере право
// участия гейтится флагом users.smsjobs_available (миграция 0216), который
// выставляет оператор через админку. Механика работает без реальной
// сим-карты: задания создаются при выдаче кода подтверждения (auth.sendCode),
// счётчик заполняется завершением заданий (smsjobs.finishJob) и командой
// сервисных аккаунтов /smsjob add; при заполнении счётчика сервисный аккаунт
// отправляет участнику гифткод премиум-подписки (messageActionGiftCode без
// таблицы с информацией) и счётчик сбрасывается.
const (
	// MaxSMSJobIDLength — предел длины id задания (smsjobs.getSmsJob).
	MaxSMSJobIDLength = 64
	// MaxSMSJobTextLength — предел длины текста задания.
	MaxSMSJobTextLength = 512
	// SMSJobDefaultRequired — необходимое кол-во смс по умолчанию
	// (параметр счётчика required_sms, хранится на участнике).
	SMSJobDefaultRequired = 10
	// SMSJobDefaultRewardMonths — месяцы премиум-подписки в награду
	// по умолчанию (параметр счётчика reward_months).
	SMSJobDefaultRewardMonths = 3
	// SMSJobsRecentWindow — окно дневного лимита, сек (24 часа).
	SMSJobsRecentWindow = 86400
	// SMSJobsRecentDailyLimit — дневной лимит отправленных смс
	// (остаток до лимита отдаётся в smsjobs.status.recent_remains).
	SMSJobsRecentDailyLimit = 50
	// SMSJobsTermsURL — ссылка на условия программы
	// (smsjobs.eligibleToJoin.terms_url / smsjobs.status.terms_url).
	SMSJobsTermsURL = "https://telegram.org/tour/sms-jobs"
	// SMSJobsMonthlySentEstimate — оценка месячного объёма смс на экране
	// подключения (smsjobs.eligibleToJoin.monthly_sent_sms).
	SMSJobsMonthlySentEstimate = SMSJobsRecentDailyLimit * 30
	// SMSJobMaxAddCount — потолок разового добавления счётчика командой
	// /smsjob add.
	SMSJobMaxAddCount = 100000
)

// Статус задания в sms_jobs.status.
const (
	SMSJobStatusPending  = "pending"
	SMSJobStatusFinished = "finished"
	SMSJobStatusFailed   = "failed"
)

// Ошибки участия в программе (проецируются RPC-слоем в NOT_ELIGIBLE /
// NOT_JOINED по документации методов).
var (
	// ErrSMSJobsNotEligible — пользователь без флага smsjobs_available
	// (smsjobs.isEligibleToJoin → 403 NOT_ELIGIBLE; smsjobs.join → 400).
	ErrSMSJobsNotEligible = errors.New("smsjobs: not eligible")
	// ErrSMSJobsNotJoined — пользователь не подключил программу
	// (smsjobs.leave/updateSettings/getStatus → 400 NOT_JOINED).
	ErrSMSJobsNotJoined = errors.New("smsjobs: not joined")
)

// UserSMSJobs — состояние участия пользователя в программе
// (user_sms_jobs; все параметры счётчика хранятся на участнике).
type UserSMSJobs struct {
	UserID             int64
	Joined             bool
	AllowInternational bool
	// RequiredSMS — необходимое кол-во смс для заполнения счётчика.
	RequiredSMS int
	// CounterSent — отправленное кол-во смс к текущему счётчику.
	CounterSent int
	// RewardMonths — длительность премиум-подписки в награду (месяцы).
	RewardMonths int
	// CounterSince — с какого момента копится текущий счётчик (unix-сек).
	CounterSince int
	// RecentSent / RecentSince — скользящее дневное окно лимита.
	RecentSent  int
	RecentSince int
	// LastGiftSlug — слаг гифткода последней награды (пусто — наград ещё не было).
	LastGiftSlug string
	// RewardClaimed — награда за текущее заполнение выдаётся/выдана.
	RewardClaimed bool
}

// Filled сообщает, заполнен ли счётчик (counter_sent >= required_sms).
func (s *UserSMSJobs) Filled() bool {
	return s != nil && s.RequiredSMS > 0 && s.CounterSent >= s.RequiredSMS
}

// SMSJob — задание на отправку кода подтверждения
// (TL smsJob#e6a1eeb8 job_id:string phone_number:string text:string).
type SMSJob struct {
	ID          string
	UserID      int64
	PhoneNumber string
	Text        string
	Status      string
	Error       string
	CreatedAt   int
	FinishedAt  int
}

// NewSMSJobID генерирует публичный id задания (16 байт hex).
func NewSMSJobID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// smsJobsRecentWindowElapsed — истекло ли дневное окно к моменту now.
func smsJobsRecentWindowElapsed(since, now int) bool {
	return since <= 0 || now-since >= SMSJobsRecentWindow
}

// SMSJobsRecentSentFor возвращает кол-во смс в актуальном дневном окне
// (smsjobs.status.recent_sent).
func SMSJobsRecentSentFor(s *UserSMSJobs, now int) int {
	if s == nil || smsJobsRecentWindowElapsed(s.RecentSince, now) {
		return 0
	}
	return s.RecentSent
}

// SMSJobsRecentRemains вычисляет остаток дневного лимита
// (smsjobs.status.recent_remains).
func SMSJobsRecentRemains(s *UserSMSJobs, now int) int {
	sent := SMSJobsRecentSentFor(s, now)
	if sent >= SMSJobsRecentDailyLimit {
		return 0
	}
	return SMSJobsRecentDailyLimit - sent
}

// SMSJobsRecentSinceFor возвращает начало актуального дневного окна
// (smsjobs.status.recent_since); окно без отправок — текущий момент.
func SMSJobsRecentSinceFor(s *UserSMSJobs, now int) int {
	if s == nil || smsJobsRecentWindowElapsed(s.RecentSince, now) {
		return now
	}
	return s.RecentSince
}
