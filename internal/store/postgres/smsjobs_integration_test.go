package postgres

// Раунды 65/67: smsjobs-стор на PostgreSQL. Раунд 67: параметры счётчика
// участника при smsjobs.join приходят из конфига оператора, а /smsjob add
// выпускает записи истории смс (Y-land «+42», статус finished) — выпущенные
// записи читаются через smsjobs.getSmsJob, повторный finishJob счётчик
// не двигает.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func TestSMSJobsStoreJoinAndIssueSentJobsPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	st := NewSMSJobStore(pool)

	// Тестовый участник: users + флаг smsjobs_available (миграция 0216).
	const userID = int64(1990006701)
	const phone = "1990006701"
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM user_sms_jobs WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM sms_jobs WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	})
	if _, err := pool.Exec(ctx, `
INSERT INTO users (id, access_hash, phone, first_name, smsjobs_available)
VALUES ($1, $1, $2, 'SMSJobs pg test', true)
ON CONFLICT (id) DO UPDATE SET smsjobs_available = true, deleted_at = NULL`, userID, phone); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	// Не участник: IssueSentJobs — NOT_JOINED.
	if _, err := st.IssueSentJobs(ctx, userID, 2, 1800000000); !errors.Is(err, domain.ErrSMSJobsNotJoined) {
		t.Fatalf("issue without join err = %v, want ErrSMSJobsNotJoined", err)
	}

	// Раунд 67: join записывает параметры счётчика из конфига оператора.
	state, err := st.Join(ctx, userID, 15, 5, 1800000000)
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if !state.Joined || state.RequiredSMS != 15 || state.RewardMonths != 5 {
		t.Fatalf("join state = %+v, want joined with required 15 reward 5", state)
	}
	// Повторный join не перезаписывает сохранённые параметры.
	if _, err := st.Join(ctx, userID, 0, 0, 1800000100); err != nil {
		t.Fatalf("re-join: %v", err)
	}
	state, err = st.Join(ctx, userID, 0, 0, 1800000100)
	if err != nil {
		t.Fatalf("join read: %v", err)
	}
	if state.RequiredSMS != 15 || state.RewardMonths != 5 {
		t.Fatalf("re-join state = %+v, want stored params preserved", state)
	}

	// Выдача записей истории: Y-land номера, статус finished.
	jobs, err := st.IssueSentJobs(ctx, userID, 3, 1800000200)
	if err != nil {
		t.Fatalf("issue sent jobs: %v", err)
	}
	if len(jobs) != 3 {
		t.Fatalf("issued = %d jobs, want 3", len(jobs))
	}
	for _, job := range jobs {
		if !strings.HasPrefix(job.PhoneNumber, domain.SMSJobsServicePhonePrefix) {
			t.Fatalf("issued phone = %q, want Y-land prefix %q", job.PhoneNumber, domain.SMSJobsServicePhonePrefix)
		}
		if len(job.PhoneNumber) != len(domain.SMSJobsServicePhonePrefix)+domain.SMSJobsServicePhoneDigits {
			t.Fatalf("issued phone = %q, want %d digits after prefix", job.PhoneNumber, domain.SMSJobsServicePhoneDigits)
		}
		if job.Status != domain.SMSJobStatusFinished || job.FinishedAt != 1800000200 {
			t.Fatalf("issued job = %+v, want finished history record", job)
		}
		if !strings.Contains(job.Text, "Telegram code:") {
			t.Fatalf("issued text = %q, want telegram code sms", job.Text)
		}
		got, found, err := st.Job(ctx, userID, job.ID)
		if err != nil || !found || got.PhoneNumber != job.PhoneNumber {
			t.Fatalf("job read back = %+v, %v, %v", got, found, err)
		}
		// Повторный finishJob по finished-записи идемпотентен, счётчик не двигает.
		done, found, err := st.FinishJob(ctx, userID, job.ID, "", 1800000300)
		if err != nil || !found || done.Status != domain.SMSJobStatusFinished {
			t.Fatalf("finish issued job = %+v, %v, %v, want idempotent finished", done, found, err)
		}
	}
	state, found, err := st.State(ctx, userID)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !found || state.CounterSent != 0 || state.RecentSent != 0 {
		t.Fatalf("state after issued jobs = %+v, %v, want untouched counters", state, found)
	}

	// Leave — участник выключился; выдача снова NOT_JOINED.
	if err := st.Leave(ctx, userID); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if _, err := st.IssueSentJobs(ctx, userID, 1, 1800000400); !errors.Is(err, domain.ErrSMSJobsNotJoined) {
		t.Fatalf("issue after leave err = %v, want ErrSMSJobsNotJoined", err)
	}
}
