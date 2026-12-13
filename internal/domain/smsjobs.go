package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

// Раунд 65: peer-to-peer login program (smsjobs) — участники программы
// с номера своего телефона отправляют коды подтверждения другим
// пользователям (smsJob#e6a1eeb8) и за заполнение счётчика отправленных смс
// получают премиум-подписку гифткодом от сервисного аккаунта. Документация:
// https://corefork.telegram.org/methods#working-with-sms-jobs.
//
// Раунд 67: параметры счётчика (необходимое кол-во смс, месяцы награды,
// дневной лимит) настраиваются оператором через .env
// (TELESRV_SMSJOBS_REQUIRED_SMS / TELESRV_SMSJOBS_REWARD_MONTHS /
// TELESRV_SMSJOBS_DAILY_LIMIT) и применяются при smsjobs.join, на экране
// подключения (smsjobs.eligibleToJoin.monthly_sent_sms) и в статусе
// (smsjobs.status.recent_remains); команда /smsjob add выпускает задания-
// записи истории смс со служебными номерами страны Y-land (код +42).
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
	// SMSJobsTermsURL — ссылка на условия программы
	// (smsjobs.eligibleToJoin.terms_url / smsjobs.status.terms_url).
	SMSJobsTermsURL = "https://telegram.org/tour/sms-jobs"
	// SMSJobMaxAddCount — потолок разового добавления счётчика командой
	// /smsjob add.
	SMSJobMaxAddCount = 100000
	// SMSJobsMaxIssuedJobsPerAdd — потолок заданий-записей истории,
	// выпускаемых одной командой /smsjob add: каждое задание уходит
	// участнику push-ом updateSmsJob, поэтому выдача ограничена независимо
	// от добавленного к счётчику количества.
	SMSJobsMaxIssuedJobsPerAdd = 100
	// SMSJobsServicePhonePrefix / SMSJobsServicePhoneDigits — служебный код
	// страны Y-land: номера смс, «отправленных» участником по заданию
	// сервисного аккаунта (/smsjob add); клиент показывает такую страну по
	// коду номера (задания из auth.sendCode несут реальный номер).
	SMSJobsServicePhonePrefix = "+42"
	SMSJobsServicePhoneDigits = 9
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

// SMSJobsRecentRemainsFor вычисляет остаток дневного лимита
// (smsjobs.status.recent_remains). Лимит задаёт оператор через .env
// (TELESRV_SMSJOBS_DAILY_LIMIT); 0 лимита (конфиг не задан и у участника
// нет необходимого кол-ва смс) означает пустой остаток.
func SMSJobsRecentRemainsFor(s *UserSMSJobs, dailyLimit, now int) int {
	if s == nil || dailyLimit <= 0 {
		return 0
	}
	sent := SMSJobsRecentSentFor(s, now)
	if sent >= dailyLimit {
		return 0
	}
	return dailyLimit - sent
}

// NewSMSJobYLandPhone генерирует номер служебной страны Y-land для заданий,
// выданных командой /smsjob add: «+42» и случайные цифры; клиент показывает
// по коду номера страну Y-land в истории отправленных смс.
func NewSMSJobYLandPhone() (string, error) {
	max := 1
	for i := 0; i < SMSJobsServicePhoneDigits; i++ {
		max *= 10
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%0*d", SMSJobsServicePhonePrefix, SMSJobsServicePhoneDigits, n.Int64()), nil
}

// SMSJobsSimulatedText — текст смс, «отправленной» участником по заданию
// сервисного аккаунта (/smsjob add): формат продуктивных сообщений Telegram
// со случайным кодом (задания-записи истории не связаны с реальными кодами
// подтверждения).
func SMSJobsSimulatedText() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Telegram code: %06d. Do not give this code to anyone, even if they say they are from Telegram!", n.Int64()), nil
}

// SMSJobsRecentSinceFor возвращает начало актуального дневного окна
// (smsjobs.status.recent_since); окно без отправок — текущий момент.
func SMSJobsRecentSinceFor(s *UserSMSJobs, now int) int {
	if s == nil || smsJobsRecentWindowElapsed(s.RecentSince, now) {
		return now
	}
	return s.RecentSince
}
