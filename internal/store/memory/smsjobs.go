package memory

import (
	"context"
	"sync"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// SMSJobStore — раунд 65: peer-to-peer login program (smsjobs), память.
// Повторяет поведение postgres.SMSJobStore для тестов; доступность участия
// читается из userStore (users.smsjobs_available).
type SMSJobStore struct {
	mu sync.RWMutex

	userStore *UserStore
	states    map[int64]*domain.UserSMSJobs
	jobs      map[string]*domain.SMSJob
}

// NewSMSJobStore создаёт память-реализацию store.SMSJobsStore; userStore
// поставляет флаг users.smsjobs_available (миграция 0216).
func NewSMSJobStore(userStore *UserStore) *SMSJobStore {
	return &SMSJobStore{
		userStore: userStore,
		states:    make(map[int64]*domain.UserSMSJobs),
		jobs:      make(map[string]*domain.SMSJob),
	}
}

func cloneSMSJobsState(st *domain.UserSMSJobs) *domain.UserSMSJobs {
	if st == nil {
		return nil
	}
	clone := *st
	return &clone
}

func cloneSMSJob(job *domain.SMSJob) *domain.SMSJob {
	if job == nil {
		return nil
	}
	clone := *job
	return &clone
}

// Eligible — флаг users.smsjobs_available из userStore.
func (s *SMSJobStore) Eligible(_ context.Context, userID int64) (bool, error) {
	if s == nil || s.userStore == nil || userID <= 0 {
		return false, nil
	}
	s.userStore.mu.RLock()
	defer s.userStore.mu.RUnlock()
	return s.userStore.smsjobsAvailable[userID], nil
}

// State читает состояние участия. Отсутствие строки — (nil, false, nil).
func (s *SMSJobStore) State(_ context.Context, userID int64) (*domain.UserSMSJobs, bool, error) {
	if s == nil || userID <= 0 {
		return nil, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.states[userID]
	if !ok {
		return nil, false, nil
	}
	return cloneSMSJobsState(st), true, nil
}

// Join включает участие (smsjobs.join); неэлегибельному — NOT_ELIGIBLE.
// Раунд 67: параметры счётчика нового участника — из конфига оператора
// (<=0 — доменные дефолты); сохранённые значения не перезаписываются.
func (s *SMSJobStore) Join(ctx context.Context, userID int64, requiredSMS, rewardMonths, now int) (*domain.UserSMSJobs, error) {
	if s == nil || userID <= 0 {
		return nil, domain.ErrSMSJobsNotEligible
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	eligible, err := s.Eligible(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, domain.ErrSMSJobsNotEligible
	}
	if requiredSMS <= 0 {
		requiredSMS = domain.SMSJobDefaultRequired
	}
	if rewardMonths <= 0 {
		rewardMonths = domain.SMSJobDefaultRewardMonths
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.states[userID]; ok {
		st.Joined = true
		return cloneSMSJobsState(st), nil
	}
	st := &domain.UserSMSJobs{
		UserID:       userID,
		Joined:       true,
		RequiredSMS:  requiredSMS,
		RewardMonths: rewardMonths,
		CounterSince: now,
		RecentSince:  now,
	}
	s.states[userID] = st
	return cloneSMSJobsState(st), nil
}

// Leave выключает участие (smsjobs.leave).
func (s *SMSJobStore) Leave(_ context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return domain.ErrSMSJobsNotJoined
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok || !st.Joined {
		return domain.ErrSMSJobsNotJoined
	}
	st.Joined = false
	return nil
}

// UpdateSettings включает allow_international (smsjobs.updateSettings).
func (s *SMSJobStore) UpdateSettings(_ context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return domain.ErrSMSJobsNotJoined
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok || !st.Joined {
		return domain.ErrSMSJobsNotJoined
	}
	st.AllowInternational = true
	return nil
}

// CreateLoginCodeJob создаёт задание произвольному подключившемуся участнику
// (кроме владельца номера).
func (s *SMSJobStore) CreateLoginCodeJob(_ context.Context, phone, text string, now int) (*domain.SMSJob, bool, error) {
	if s == nil || phone == "" || text == "" {
		return nil, false, nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	jobID, err := domain.NewSMSJobID()
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ownerUserID := int64(-1)
	if s.userStore != nil {
		s.userStore.mu.RLock()
		for id, u := range s.userStore.byID {
			if u.Phone == phone {
				ownerUserID = id
				break
			}
		}
		s.userStore.mu.RUnlock()
	}
	// Детерминированный выбор: минимальный подключившийся участник,
	// кроме владельца номера.
	var picked int64
	for id, st := range s.states {
		if !st.Joined || id == ownerUserID {
			continue
		}
		if eligible := s.userEligibleLocked(id); !eligible {
			continue
		}
		if picked == 0 || id < picked {
			picked = id
		}
	}
	if picked == 0 {
		return nil, false, nil
	}
	job := &domain.SMSJob{
		ID:          jobID,
		UserID:      picked,
		PhoneNumber: phone,
		Text:        text,
		Status:      domain.SMSJobStatusPending,
		CreatedAt:   now,
	}
	s.jobs[job.ID] = job
	return cloneSMSJob(job), true, nil
}

// userEligibleLocked — флаг участия (s.mu захвачен, userStore.mu.RLock — нет:
// чтение мапы флага защищено своим RWMutex).
func (s *SMSJobStore) userEligibleLocked(userID int64) bool {
	if s.userStore == nil {
		return false
	}
	s.userStore.mu.RLock()
	defer s.userStore.mu.RUnlock()
	return s.userStore.smsjobsAvailable[userID]
}

// Job читает задание участника (smsjobs.getSmsJob).
func (s *SMSJobStore) Job(_ context.Context, userID int64, jobID string) (*domain.SMSJob, bool, error) {
	if s == nil || userID <= 0 || jobID == "" {
		return nil, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	job, ok := s.jobs[jobID]
	if !ok || job.UserID != userID {
		return nil, false, nil
	}
	return cloneSMSJob(job), true, nil
}

// FinishJob завершает задание: finished + счётчик +1 либо failed.
func (s *SMSJobStore) FinishJob(_ context.Context, userID int64, jobID, jobErr string, now int) (*domain.SMSJob, bool, error) {
	if s == nil || userID <= 0 || jobID == "" {
		return nil, false, nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[jobID]
	if !ok || job.UserID != userID {
		return nil, false, nil
	}
	if job.Status != domain.SMSJobStatusPending {
		return cloneSMSJob(job), true, nil
	}
	if jobErr != "" {
		job.Status = domain.SMSJobStatusFailed
		job.Error = jobErr
	} else {
		job.Status = domain.SMSJobStatusFinished
	}
	job.FinishedAt = now
	s.jobs[jobID] = job
	if jobErr == "" {
		if err := s.bumpCountersLocked(userID, 1, now); err != nil {
			return nil, false, err
		}
	}
	return cloneSMSJob(job), true, nil
}

// bumpCountersLocked двигает счётчик и дневное окно (s.mu захвачен).
func (s *SMSJobStore) bumpCountersLocked(userID int64, count, now int) error {
	st, ok := s.states[userID]
	if !ok || !st.Joined {
		return domain.ErrSMSJobsNotJoined
	}
	if st.RecentSince <= 0 || now-st.RecentSince >= domain.SMSJobsRecentWindow {
		st.RecentSince = now
		st.RecentSent = count
	} else {
		st.RecentSent += count
	}
	if st.CounterSince <= 0 {
		st.CounterSince = now
	}
	st.CounterSent += count
	return nil
}

// AddCounter добавляет count к счётчику участника (/smsjob add).
func (s *SMSJobStore) AddCounter(_ context.Context, userID int64, count int, now int) (*domain.UserSMSJobs, error) {
	if s == nil || userID <= 0 || count <= 0 {
		return nil, domain.ErrSMSJobsNotJoined
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.bumpCountersLocked(userID, count, now); err != nil {
		return nil, err
	}
	return cloneSMSJobsState(s.states[userID]), nil
}

// ClaimReward однопобедно отмечает выдачу награды за заполненный счётчик.
func (s *SMSJobStore) ClaimReward(_ context.Context, userID int64) (*domain.UserSMSJobs, bool, error) {
	if s == nil || userID <= 0 {
		return nil, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok || st.RewardClaimed || !st.Filled() {
		return nil, false, nil
	}
	st.RewardClaimed = true
	return cloneSMSJobsState(st), true, nil
}

// CompleteReward завершает выдачу награды: сброс счётчика + слаг.
func (s *SMSJobStore) CompleteReward(_ context.Context, userID int64, slug string, now int) error {
	if s == nil || userID <= 0 {
		return nil
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok || !st.RewardClaimed {
		return nil
	}
	st.CounterSent = 0
	st.CounterSince = now
	st.LastGiftSlug = slug
	st.RewardClaimed = false
	return nil
}

// ReleaseReward откатывает claim при ошибке выдачи награды.
func (s *SMSJobStore) ReleaseReward(_ context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok {
		return nil
	}
	st.RewardClaimed = false
	return nil
}

// IssueSentJobs выпускает count заданий-записей истории смс (раунд 67,
// /smsjob add): Y-land «+42», статус finished. Не участник — NOT_JOINED.
func (s *SMSJobStore) IssueSentJobs(_ context.Context, userID int64, count, now int) ([]*domain.SMSJob, error) {
	if s == nil || userID <= 0 || count <= 0 {
		return nil, domain.ErrSMSJobsNotJoined
	}
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[userID]
	if !ok || !st.Joined {
		return nil, domain.ErrSMSJobsNotJoined
	}
	jobs := make([]*domain.SMSJob, 0, count)
	for i := 0; i < count; i++ {
		id, err := domain.NewSMSJobID()
		if err != nil {
			return nil, err
		}
		phone, err := domain.NewSMSJobYLandPhone()
		if err != nil {
			return nil, err
		}
		text, err := domain.SMSJobsSimulatedText()
		if err != nil {
			return nil, err
		}
		job := &domain.SMSJob{ID: id, UserID: userID, PhoneNumber: phone,
			Text: text, Status: domain.SMSJobStatusFinished,
			CreatedAt: now, FinishedAt: now}
		s.jobs[id] = job
		jobs = append(jobs, cloneSMSJob(job))
	}
	return jobs, nil
}

// Reset операторски снимает участие и обнуляет счётчики.
func (s *SMSJobStore) Reset(_ context.Context, userID int64) error {
	if s == nil || userID <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.states, userID)
	return nil
}

// AllJobs — тестовый доступ к заданиям участника (включая выданные
// IssueSentJobs записи истории); в интерфейсе стора не нужен.
func (s *SMSJobStore) AllJobs(userID int64) []*domain.SMSJob {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.SMSJob, 0)
	for _, job := range s.jobs {
		if job.UserID == userID {
			out = append(out, cloneSMSJob(job))
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].CreatedAt < out[j-1].CreatedAt; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Гарантия соответствия интерфейсу store.SMSJobsStore.
var _ store.SMSJobsStore = (*SMSJobStore)(nil)
