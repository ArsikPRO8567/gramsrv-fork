package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// filterChatInvitePrivacy evaluates the whole target vector through the
// privacy read model before any membership write. The returned slices preserve
// request order.
func (r *Router) filterChatInvitePrivacy(ctx context.Context, inviterUserID int64, targetUserIDs []int64) ([]int64, []tg.MissingInvitee, error) {
	if len(targetUserIDs) == 0 {
		return nil, nil, nil
	}
	// Раунд 70: удалённые аккаунты не добавляются в чаты/каналы/группы —
	// приглашённый «Deleted Account» попадает в missing_invitees, остальные
	// приглашения продолжают исполняться (частичная семантика Telegram).
	deleted := make(map[int64]bool, len(targetUserIDs))
	if r.deps.Users != nil {
		targets, err := r.deps.Users.ByIDs(ctx, inviterUserID, targetUserIDs)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range targets {
			if t.Deleted {
				deleted[t.ID] = true
			}
		}
	}
	if r.deps.Privacy == nil {
		allowed := make([]int64, 0, len(targetUserIDs))
		missing := make([]tg.MissingInvitee, 0)
		for _, targetUserID := range targetUserIDs {
			if deleted[targetUserID] {
				missing = append(missing, tg.MissingInvitee{UserID: targetUserID})
				continue
			}
			allowed = append(allowed, targetUserID)
		}
		return allowed, missing, nil
	}
	visible := make(map[int64]bool, len(targetUserIDs))
	if batch, ok := r.deps.Privacy.(batchPrivacyEvaluator); ok {
		matrix, err := batch.CanSeeBatch(ctx, targetUserIDs, inviterUserID, []domain.PrivacyKey{domain.PrivacyKeyChatInvite})
		if err != nil {
			return nil, nil, err
		}
		for _, targetUserID := range targetUserIDs {
			visible[targetUserID] = matrix[targetUserID][domain.PrivacyKeyChatInvite]
		}
	} else {
		for _, targetUserID := range targetUserIDs {
			allowed, err := r.deps.Privacy.CanSee(ctx, targetUserID, inviterUserID, domain.PrivacyKeyChatInvite)
			if err != nil {
				return nil, nil, err
			}
			visible[targetUserID] = allowed
		}
	}
	allowed := make([]int64, 0, len(targetUserIDs))
	missing := make([]tg.MissingInvitee, 0)
	for _, targetUserID := range targetUserIDs {
		if visible[targetUserID] && !deleted[targetUserID] {
			allowed = append(allowed, targetUserID)
			continue
		}
		missing = append(missing, tg.MissingInvitee{UserID: targetUserID})
	}
	return allowed, missing, nil
}

func emptyInvitedUsersUpdates(date int) *tg.Updates {
	return &tg.Updates{
		Updates: []tg.UpdateClass{},
		Users:   []tg.UserClass{},
		Chats:   []tg.ChatClass{},
		Date:    date,
		Seq:     0,
	}
}
