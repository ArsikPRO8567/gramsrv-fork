package store

import (
	"context"
	"time"

	"telesrv/internal/domain"
)

// AccountLifecycleStore owns the atomic boundary between tombstoning a user,
// purging private account state, revoking authorizations and enqueueing
// non-pts updateUser notifications.
type AccountLifecycleStore interface {
	AccountDeletionSnapshot(ctx context.Context, userID int64) (domain.AccountDeletionSnapshot, bool, error)
	ScheduleAccountDeletion(ctx context.Context, req domain.ScheduleAccountDeletion) (domain.AccountDeletionRequest, bool, error)
	PendingAccountDeletionByHash(ctx context.Context, userID int64, digest [32]byte) (domain.AccountDeletionRequest, bool, error)
	ExecuteAccountDeletion(ctx context.Context, userID int64, source domain.AccountDeletionSource, reason string, now time.Time) (domain.AccountDeletionResult, error)
	// ExecuteOperatorAccountDeletion (раунд 70) — ручное удаление аккаунта
	// оператором из панели (admin_delete): восстанавливающий путь с
	// разовой настройкой сброса сессий.
	ExecuteOperatorAccountDeletion(ctx context.Context, userID int64, reason string, resetSessions bool, now time.Time) (domain.AccountDeletionResult, error)
	// RestoreAccount (раунд 70) — восстановление удалённого аккаунта:
	// tombstone снимается, заблокированные номер/юзернейм освобождаются.
	RestoreAccount(ctx context.Context, userID int64, now time.Time) (domain.User, error)
	CancelAccountDeletion(ctx context.Context, userID int64, digest [32]byte, now time.Time) ([]domain.Authorization, error)
	DueAccountDeletions(ctx context.Context, now time.Time, limit int) ([]domain.AccountDeletionCandidate, error)
	ClaimAccountDeletionNotifications(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]domain.AccountDeletionNotification, error)
	CompleteAccountDeletionNotification(ctx context.Context, id int64, now time.Time) error
}
