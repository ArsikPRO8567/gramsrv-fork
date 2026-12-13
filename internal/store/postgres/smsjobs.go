package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store/postgres/sqlcgen"
)

// SMSJobStore — раунд 65: peer-to-peer login program (smsjobs), PostgreSQL.
// Документация: https://corefork.telegram.org/methods#working-with-sms-jobs.
// Состояние участия — user_sms_jobs (все параметры счётчика на участнике),
// задания — sms_jobs (smsJob#e6a1eeb8).
type SMSJobStore struct {
	db sqlcgen.DBTX
	q  *sqlcgen.Queries
}

// NewSMSJobStore создаёт SMSJobStore на pgx-пуле или транзакции.
func NewSMSJobStore(db sqlcgen.DBTX) *SMSJobStore {
	return &SMSJobStore{db: db, q: sqlcgen.New(db)}
}

func scanUserSMSJobs(row pgx.Row) (*domain.UserSMSJobs, error) {
	var st domain.UserSMSJobs
	err := row.Scan(&st.UserID, &st.Joined, &st.AllowInternational, &st.RequiredSMS,
		&st.CounterSent, &st.RewardMonths, &st.CounterSince, &st.RecentSent,
		&st.RecentSince, &st.LastGiftSlug, &st.RewardClaimed)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

const userSMSJobsColumns = `user_id, joined, allow_international, required_sms, counter_sent, reward_months, counter_since, recent_sent, recent_since, last_gift_slug, reward_claimed`

// Eligible сообщает, доступно ли участие (users.smsjobs_available).
func (s *SMSJobStore) Eligible(ctx context.Context, userID int64) (bool, error) {
	if s == nil || userID <= 0 {
		return false, nil
	}
	var eligible bool
	err := s.db.QueryRow(ctx,
		`SELECT smsjobs_available FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&eligible)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("read user smsjobs_available: %w", err)
	}
	return eligible, nil
}

// State читает состояние участия. Отсутствие строки — (nil, false, nil).
func (s *SMSJobStore) State(ctx context.Context, userID int64) (*domain.UserSMSJobs, bool, error) {
	if s == nil || userID <= 0 {
		return nil, false, nil
	}
	st, err := scanUserSMSJobs(s.db.QueryRow(ctx,
		`SELECT `+userSMSJobsColumns+` FROM user_sms_jobs WHERE user_id = $1`, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read user smsjobs state: %w", err)
	}
	return st, true, nil
}

// Join включает участие (smsjobs.join): строка user_sms_jobs создаётся
// только элегибельному пользователю; повторный join — идемпотентное чтение.
// Раунд 67: параметры счётчика нового участника (required_sms /
// reward_months) берутся из конфига оператора; при повторном join
// сохранённые значения не перезаписываются.
func (s *SMSJobStore) Join(ctx context.Context, userID int64, requiredSMS, rewardMonths, now int) (*domain.UserSMSJobs, error) {
	if s == nil || userID <= 0 {
		return nil, domain.ErrSMSJobsNotEligible
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	if requiredSMS <= 0 {
		requiredSMS = domain.SMSJobDefaultRequired
	}
	if rewardMonths <= 0 {
		rewardMonths = domain.SMSJobDefaultRewardMonths
	}
	st, err := scanUserSMSJobs(s.db.QueryRow(ctx, `
INSERT INTO user_sms_jobs (user_id, joined, required_sms, reward_months, counter_since, recent_since)
SELECT u.id, true, $2, $3, $4, $4 FROM users u
WHERE u.id = $1 AND u.smsjobs_available AND u.deleted_at IS NULL
ON CONFLICT (user_id) DO UPDATE SET joined = true, updated_at = now()
RETURNING `+userSMSJobsColumns, userID, requiredSMS, rewardMonths, now))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSMSJobsNotEligible
		}
		return nil, fmt.Errorf("join smsjobs: %w", err)
	}
	return st, nil
}

// Leave выключает участие (smsjobs.leave): не участник — NOT_JOINED.
func (s *SMSJobStore) Leave(ctx context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return domain.ErrSMSJobsNotJoined
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE user_sms_jobs SET joined = false, updated_at = now() WHERE user_id = $1 AND joined`, userID)
	if err != nil {
		return fmt.Errorf("leave smsjobs: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSMSJobsNotJoined
	}
	return nil
}

// UpdateSettings включает allow_international (smsjobs.updateSettings).
func (s *SMSJobStore) UpdateSettings(ctx context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return domain.ErrSMSJobsNotJoined
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE user_sms_jobs SET allow_international = true, updated_at = now() WHERE user_id = $1 AND joined`, userID)
	if err != nil {
		return fmt.Errorf("update smsjobs settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSMSJobsNotJoined
	}
	return nil
}

// CreateLoginCodeJob создаёт задание на отправку кода подтверждения
// произвольному подключившемуся участнику (кроме владельца номера).
func (s *SMSJobStore) CreateLoginCodeJob(ctx context.Context, phone, text string, now int) (*domain.SMSJob, bool, error) {
	if s == nil || phone == "" || text == "" {
		return nil, false, nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	jobID, err := domain.NewSMSJobID()
	if err != nil {
		return nil, false, fmt.Errorf("generate sms job id: %w", err)
	}
	var (
		job         domain.SMSJob
		participant int64
	)
	err = s.db.QueryRow(ctx, `
WITH participant AS (
    SELECT u.id
    FROM users u
    JOIN user_sms_jobs sj ON sj.user_id = u.id
    WHERE u.smsjobs_available AND sj.joined AND u.deleted_at IS NULL AND u.phone <> $1
    ORDER BY random()
    LIMIT 1
    FOR UPDATE OF sj
)
INSERT INTO sms_jobs (job_id, user_id, phone_number, text, status, created_at)
SELECT $2, participant.id, $1, $3, 'pending', $4 FROM participant
RETURNING user_id, job_id, phone_number, text, status, error, created_at, finished_at`,
		phone, jobID, text, now).Scan(&participant, &job.ID, &job.PhoneNumber, &job.Text,
		&job.Status, &job.Error, &job.CreatedAt, &job.FinishedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Подключившихся участников нет — код доставляется штатно.
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("create sms job: %w", err)
	}
	job.UserID = participant
	return &job, true, nil
}

// Job читает задание участника (smsjobs.getSmsJob).
func (s *SMSJobStore) Job(ctx context.Context, userID int64, jobID string) (*domain.SMSJob, bool, error) {
	if s == nil || userID <= 0 || jobID == "" {
		return nil, false, nil
	}
	var job domain.SMSJob
	err := s.db.QueryRow(ctx, `
SELECT job_id, user_id, phone_number, text, status, error, created_at, finished_at
FROM sms_jobs WHERE job_id = $1 AND user_id = $2`, jobID, userID).Scan(
		&job.ID, &job.UserID, &job.PhoneNumber, &job.Text, &job.Status,
		&job.Error, &job.CreatedAt, &job.FinishedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read sms job: %w", err)
	}
	return &job, true, nil
}

// FinishJob завершает задание: без ошибки — finished + счётчик +1,
// с ошибкой — failed. Повторное завершение — идемпотентный возврат.
func (s *SMSJobStore) FinishJob(ctx context.Context, userID int64, jobID, jobErr string, now int) (*domain.SMSJob, bool, error) {
	if s == nil || userID <= 0 || jobID == "" {
		return nil, false, nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	status := domain.SMSJobStatusFinished
	if jobErr != "" {
		status = domain.SMSJobStatusFailed
	}
	tag, err := s.db.Exec(ctx, `
UPDATE sms_jobs SET status = $3, error = $4, finished_at = $5
WHERE job_id = $1 AND user_id = $2 AND status = 'pending'`,
		jobID, userID, status, jobErr, now)
	if err != nil {
		return nil, false, fmt.Errorf("finish sms job: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Уже завершено (идемпотентный повтор) или чужой/неизвестный id.
		job, found, err := s.Job(ctx, userID, jobID)
		if err != nil || !found {
			return nil, false, err
		}
		return job, true, nil
	}
	if jobErr == "" {
		if err := s.bumpSMSJobsCounters(ctx, userID, 1, now); err != nil {
			return nil, false, err
		}
	}
	job, found, err := s.Job(ctx, userID, jobID)
	if err != nil || !found {
		return nil, false, err
	}
	return job, true, nil
}

// bumpSMSJobsCounters двигает счётчик участника и скользящее дневное окно:
// counter_sent += count; recent_* сбрасываются, если окно (24ч) истекло.
func (s *SMSJobStore) bumpSMSJobsCounters(ctx context.Context, userID int64, count, now int) error {
	tag, err := s.db.Exec(ctx, `
UPDATE user_sms_jobs SET
    counter_sent = counter_sent + $2,
    recent_sent = CASE WHEN recent_since <= 0 OR $3 - recent_since >= $4 THEN $2 ELSE recent_sent + $2 END,
    recent_since = CASE WHEN recent_since <= 0 OR $3 - recent_since >= $4 THEN $3 ELSE recent_since END,
    counter_since = CASE WHEN counter_since <= 0 THEN $3 ELSE counter_since END,
    updated_at = now()
WHERE user_id = $1 AND joined`, userID, count, now, domain.SMSJobsRecentWindow)
	if err != nil {
		return fmt.Errorf("bump smsjobs counters: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSMSJobsNotJoined
	}
	return nil
}

// AddCounter добавляет count к счётчику участника (/smsjob add).
func (s *SMSJobStore) AddCounter(ctx context.Context, userID int64, count int, now int) (*domain.UserSMSJobs, error) {
	if s == nil || userID <= 0 || count <= 0 {
		return nil, domain.ErrSMSJobsNotJoined
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	if err := s.bumpSMSJobsCounters(ctx, userID, count, now); err != nil {
		return nil, err
	}
	st, found, err := s.State(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, domain.ErrSMSJobsNotJoined
	}
	return st, nil
}

// ClaimReward однопобедно отмечает выдачу награды за заполненный счётчик.
func (s *SMSJobStore) ClaimReward(ctx context.Context, userID int64) (*domain.UserSMSJobs, bool, error) {
	if s == nil || userID <= 0 {
		return nil, false, nil
	}
	st, err := scanUserSMSJobs(s.db.QueryRow(ctx, `
UPDATE user_sms_jobs SET reward_claimed = true, updated_at = now()
WHERE user_id = $1 AND reward_claimed = false AND counter_sent >= required_sms
RETURNING `+userSMSJobsColumns, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("claim smsjobs reward: %w", err)
	}
	return st, true, nil
}

// CompleteReward завершает выдачу награды: сброс счётчика + слаг гифткода.
func (s *SMSJobStore) CompleteReward(ctx context.Context, userID int64, slug string, now int) error {
	if s == nil || userID <= 0 {
		return nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	_, err := s.db.Exec(ctx, `
UPDATE user_sms_jobs SET counter_sent = 0, counter_since = $2, last_gift_slug = $3,
    reward_claimed = false, updated_at = now()
WHERE user_id = $1 AND reward_claimed`, userID, now, slug)
	if err != nil {
		return fmt.Errorf("complete smsjobs reward: %w", err)
	}
	return nil
}

// ReleaseReward откатывает claim при ошибке выдачи награды.
func (s *SMSJobStore) ReleaseReward(ctx context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return nil
	}
	_, err := s.db.Exec(ctx,
		`UPDATE user_sms_jobs SET reward_claimed = false, updated_at = now() WHERE user_id = $1 AND reward_claimed`, userID)
	if err != nil {
		return fmt.Errorf("release smsjobs reward: %w", err)
	}
	return nil
}

// IssueSentJobs выпускает count заданий-записей истории смс участнику
// (раунд 67, /smsjob add): служебные номера Y-land («+42»), статус
// finished (записи уже «отправлены» сервисным аккаунтом — участнику не
// требуется отправлять или завершать их, finishJob по finished-заданию
// идемпотентен и счётчик не двигает). Не участник — ErrSMSJobsNotJoined.
func (s *SMSJobStore) IssueSentJobs(ctx context.Context, userID int64, count, now int) ([]*domain.SMSJob, error) {
	if s == nil || userID <= 0 || count <= 0 {
		return nil, domain.ErrSMSJobsNotJoined
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	ids := make([]string, 0, count)
	phones := make([]string, 0, count)
	texts := make([]string, 0, count)
	jobs := make([]*domain.SMSJob, 0, count)
	for i := 0; i < count; i++ {
		id, err := domain.NewSMSJobID()
		if err != nil {
			return nil, fmt.Errorf("generate sms job id: %w", err)
		}
		phone, err := domain.NewSMSJobYLandPhone()
		if err != nil {
			return nil, fmt.Errorf("generate y-land phone: %w", err)
		}
		text, err := domain.SMSJobsSimulatedText()
		if err != nil {
			return nil, fmt.Errorf("generate simulated sms text: %w", err)
		}
		ids = append(ids, id)
		phones = append(phones, phone)
		texts = append(texts, text)
		jobs = append(jobs, &domain.SMSJob{ID: id, UserID: userID,
			PhoneNumber: phone, Text: text, Status: domain.SMSJobStatusFinished,
			CreatedAt: now, FinishedAt: now})
	}
	tag, err := s.db.Exec(ctx, `
INSERT INTO sms_jobs (job_id, user_id, phone_number, text, status, created_at, finished_at)
SELECT u.jid, $2, u.ph, u.tx, 'finished', $3, $3
FROM unnest($1::varchar[], $4::varchar[], $5::text[]) AS u(jid, ph, tx)
WHERE EXISTS (SELECT 1 FROM user_sms_jobs sj WHERE sj.user_id = $2 AND sj.joined)`, ids, userID, now, phones, texts)
	if err != nil {
		return nil, fmt.Errorf("issue sms jobs: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.ErrSMSJobsNotJoined
	}
	if int(tag.RowsAffected()) != count {
		// Частичная вставка (конкурентный leave) — возвращаем вставленное.
		jobs = jobs[:tag.RowsAffected()]
	}
	return jobs, nil
}

// Reset операторски снимает участие и обнуляет счётчики.
func (s *SMSJobStore) Reset(ctx context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return nil
	}
	_, err := s.db.Exec(ctx, `DELETE FROM user_sms_jobs WHERE user_id = $1`, userID)
	if err != nil {
		return fmt.Errorf("reset smsjobs state: %w", err)
	}
	return nil
}
