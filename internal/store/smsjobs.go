package store

import (
	"context"

	"telesrv/internal/domain"
)

// SMSJobsStore — раунд 65: peer-to-peer login program (smsjobs),
// https://corefork.telegram.org/methods#working-with-sms-jobs.
// Состояние участия (user_sms_jobs), задания на отправку кода (sms_jobs)
// и счётчик наград. Реализации: postgres (прод), memory (тесты).
type SMSJobsStore interface {
	// Eligible сообщает, доступно ли пользователю участие в программе
	// (users.smsjobs_available, миграция 0216). Отсутствие строки = false.
	Eligible(ctx context.Context, userID int64) (bool, error)
	// State читает состояние участия. Отсутствие строки — (nil, false, nil).
	State(ctx context.Context, userID int64) (*domain.UserSMSJobs, bool, error)
	// Join включает участие (smsjobs.join). Неэлегибельный пользователь —
	// domain.ErrSMSJobsNotEligible; повторный join — идемпотентное чтение.
	// requiredSMS/rewardMonths — параметры счётчика нового участника
	// (раунд 67: .env TELESRV_SMSJOBS_REQUIRED_SMS /
	// TELESRV_SMSJOBS_REWARD_MONTHS; <=0 — доменные дефолты); у уже
	// подключившегося участника значения не перезаписываются.
	Join(ctx context.Context, userID int64, requiredSMS, rewardMonths, now int) (*domain.UserSMSJobs, error)
	// Leave выключает участие (smsjobs.leave). Не участник —
	// domain.ErrSMSJobsNotJoined.
	Leave(ctx context.Context, userID int64) error
	// UpdateSettings включает allow_international (smsjobs.updateSettings).
	// Не участник — domain.ErrSMSJobsNotJoined.
	UpdateSettings(ctx context.Context, userID int64) error
	// CreateLoginCodeJob создаёт задание на отправку кода подтверждения
	// для произвольного подключившегося участника (кроме владельца номера
	// phone — участник не отправляет смс самому себе). Текст задания —
	// готовый текст смс с кодом. Подключившихся участников нет —
	// (nil, false, nil).
	CreateLoginCodeJob(ctx context.Context, phone, text string, now int) (*domain.SMSJob, bool, error)
	// Job читает задание участника (smsjobs.getSmsJob). Чужой или
	// неизвестный id — (nil, false, nil).
	Job(ctx context.Context, userID int64, jobID string) (*domain.SMSJob, bool, error)
	// FinishJob завершает задание (smsjobs.finishJob): jobErr != "" —
	// status=failed без счётчика, иначе status=finished и счётчик +1.
	// Повторное завершение — идемпотентный возврат задания без счётчика.
	// Чужой/неизвестный id — (nil, false, nil).
	FinishJob(ctx context.Context, userID int64, jobID, jobErr string, now int) (*domain.SMSJob, bool, error)
	// AddCounter добавляет count к счётчику участника (/smsjob add) и
	// двигает дневное окно. Не участник — domain.ErrSMSJobsNotJoined.
	AddCounter(ctx context.Context, userID int64, count int, now int) (*domain.UserSMSJobs, error)
	// ClaimReward однопобедно отмечает выдачу награды за заполненный
	// счётчик. Награда уже выдаётся или счётчик не заполнен —
	// (nil, false, nil).
	ClaimReward(ctx context.Context, userID int64) (*domain.UserSMSJobs, bool, error)
	// CompleteReward завершает выдачу награды: сброс счётчика и запись
	// слага гифткода (последняя награда для smsjobs.status).
	CompleteReward(ctx context.Context, userID int64, slug string, now int) error
	// ReleaseReward откатывает claim при ошибке выдачи награды — счётчик
	// остаётся заполненным, следующая попытка повторит выдачу.
	ReleaseReward(ctx context.Context, userID int64) error
	// IssueSentJobs выпускает count уже отправленных заданий участнику
	// (раунд 67, /smsjob add): записи истории смс со служебными номерами
	// Y-land (страна по коду +42), статус finished — участнику не требуется
	// ничего отправлять или завершать (повторный finishJob не считает).
	// Не участник — domain.ErrSMSJobsNotJoined.
	IssueSentJobs(ctx context.Context, userID int64, count, now int) ([]*domain.SMSJob, error)
	// Reset операторски снимает участие и обнуляет счётчики (удаление строки).
	Reset(ctx context.Context, userID int64) error
}
