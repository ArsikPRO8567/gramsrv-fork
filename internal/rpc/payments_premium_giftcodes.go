package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

// registerPremiumGiftCodes wires the redeemable Premium gift code RPC pair:
// payments.checkGiftCode (pre-import preview) and payments.applyGiftCode
// (first redemption wins). Codes are produced by the /premium command with
// is_giftcode=true and travel inside messageActionGiftCode service messages,
// so any account that learns the slug can activate it or forward it.
func (r *Router) registerPremiumGiftCodes(d *tlprofile.Dispatcher) {
	registerRPC[*tg.PaymentsCheckGiftCodeRequest](d, tlprofile.SemanticMethodPaymentsCheckGiftCode, func(ctx context.Context, req *tg.PaymentsCheckGiftCodeRequest) (any, error) {
		return r.onPaymentsCheckGiftCode(ctx, req)
	})
	registerRPC[*tg.PaymentsApplyGiftCodeRequest](d, tlprofile.SemanticMethodPaymentsApplyGiftCode, func(ctx context.Context, req *tg.PaymentsApplyGiftCodeRequest) (any, error) {
		return r.onPaymentsApplyGiftCode(ctx, req)
	})
}

func (r *Router) onPaymentsCheckGiftCode(ctx context.Context, req *tg.PaymentsCheckGiftCodeRequest) (*tg.PaymentsCheckedGiftCode, error) {
	if req == nil || req.Slug == "" {
		return nil, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
	}
	if r.deps.Premium == nil {
		return nil, notImplementedErr()
	}
	code, found, err := r.deps.Premium.GiftCode(ctx, req.Slug)
	if err != nil {
		return nil, internalErr()
	}
	if !found || code.Slug != req.Slug {
		return nil, tgerr400("PREMIUM_GIFT_CODE_INVALID")
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	out := &tg.PaymentsCheckedGiftCode{
		Date: code.CreatedAt,
		Days: domain.PremiumGiftStickerDays(code.Months),
	}
	if code.RedeemedBy > 0 {
		out.SetUsedDate(code.RedeemedAt)
		out.SetToID(code.RedeemedBy)
	}
	out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, premiumGiftCodeUsers(code, userID)))
	return out, nil
}

func (r *Router) onPaymentsApplyGiftCode(ctx context.Context, req *tg.PaymentsApplyGiftCodeRequest) (tg.UpdatesClass, error) {
	if req == nil || req.Slug == "" {
		return nil, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
	}
	if r.deps.Premium == nil {
		return nil, notImplementedErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	entitlement, user, err := r.deps.Premium.RedeemGiftCode(ctx, domain.PremiumGiftCodeRedeemRequest{
		Slug:            req.Slug,
		RedeemBy:        userID,
		Date:            int(r.clock.Now().Unix()),
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrPremiumGiftCodeInvalid):
			return nil, tgerr.New(400, "PREMIUM_GIFT_CODE_INVALID")
		case errors.Is(err, domain.ErrPremiumGiftCodeRedeemed):
			return nil, tgerr.New(400, "PREMIUM_GIFT_CODE_REDEEMED")
		case errors.Is(err, domain.ErrPremiumRecipientInvalid):
			return nil, tgerr.New(400, "USER_NOT_PARTICIPANT")
		default:
			return nil, internalErr()
		}
	}
	// The redeemed subscription mirrors an admin grant: refresh the account
	// projection and push updateUser so every session of the redeemer sees the
	// new premium expiry immediately.
	r.NotifyUserChanged(ctx, user)
	_ = entitlement
	return &tg.Updates{Users: tgUsersForViewer(userID, []domain.User{user})}, nil
}

// premiumGiftCodeUsers lists the accounts worth projecting for a checked code:
// the redeemer (if any) and the viewer itself for consent screens.
func premiumGiftCodeUsers(code domain.PremiumGiftCode, viewerID int64) []int64 {
	ids := make([]int64, 0, 2)
	if code.RedeemedBy > 0 {
		ids = append(ids, code.RedeemedBy)
	}
	if viewerID > 0 && viewerID != code.RedeemedBy {
		ids = append(ids, viewerID)
	}
	return ids
}
