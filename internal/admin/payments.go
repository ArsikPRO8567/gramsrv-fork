package admin

// Раунд 56: административные команды оплаты — рабочие реквизиты банковских
// карт и настраиваемые варианты покупки звёзд. Вызываются админ-панелью
// («Звёзды и Premium») через internal/adminapi с командным журналом
// (dry-run → confirm), как premium.plan.upsert.

import (
	"context"
	"fmt"
	"strings"

	"telesrv/internal/domain"
)

const (
	ActionUpsertPaymentCard   = "payments.card.upsert"
	ActionDeletePaymentCard   = "payments.card.delete"
	ActionUpsertStarsOption   = "stars.option.upsert"
	ActionDeleteStarsOption   = "stars.option.delete"
)

// PaymentCardsService — хранилище рабочих реквизитов и звёздных вариантов.
type PaymentCardsService interface {
	UpsertCard(ctx context.Context, req domain.PaymentCardCredentialUpsertRequest) (domain.PaymentCardCredential, error)
	DeleteCard(ctx context.Context, id int64) (bool, error)
	UpsertStarsPurchaseOption(ctx context.Context, req domain.StarsPurchaseOptionUpsertRequest) (domain.StarsPurchaseOption, error)
	DeleteStarsPurchaseOption(ctx context.Context, kind domain.StarsPurchaseOptionKind, stars int64, currency string) (bool, error)
}

// UpsertPaymentCardRequest — создание/обновление рабочего реквизита.
type UpsertPaymentCardRequest struct {
	CommandMeta
	ID           int64  `json:"id"`
	Label        string `json:"label"`
	CardNumber   string `json:"card_number"`
	ExpiryMonth  int    `json:"expiry_month"`
	ExpiryYear   int    `json:"expiry_year"`
	CVC          string `json:"cvc"`
	Enabled      bool   `json:"enabled"`
	ExpectedVer  int64  `json:"expected_version"`
}

// UpsertPaymentCard записывает рабочий реквизит (только цифры номера).
func (s *Service) UpsertPaymentCard(ctx context.Context, req UpsertPaymentCardRequest) (CommandResult, error) {
	if s == nil || s.paymentCards == nil {
		return CommandResult{}, fmt.Errorf("admin payment cards dependency is not configured")
	}
	number := domain.NormalizeCardNumber(req.CardNumber)
	if !domain.ValidCardNumber(number) {
		return CommandResult{}, domain.ErrPaymentCardInvalid
	}
	details := map[string]any{
		"id": req.ID, "label": req.Label, "card_number": domain.MaskedCardNumber(number),
		"expiry_month": req.ExpiryMonth, "expiry_year": req.ExpiryYear, "enabled": req.Enabled,
	}
	return s.runCommand(ctx, req.CommandMeta, ActionUpsertPaymentCard, 0, domain.Peer{}, req,
		func() (CommandResult, error) {
			if req.DryRun {
				return CommandResult{Message: "payment card validated", Details: details}, nil
			}
			card, err := s.paymentCards.UpsertCard(ctx, domain.PaymentCardCredentialUpsertRequest{
				ID: req.ID, Label: strings.TrimSpace(req.Label), CardNumber: number,
				ExpiryMonth: req.ExpiryMonth, ExpiryYear: req.ExpiryYear, CVC: strings.TrimSpace(req.CVC),
				Enabled: req.Enabled, ExpectedVersion: req.ExpectedVer,
				ActorUserID: premiumAdminActorID(req.Actor), Date: int(s.now().Unix()),
				Reason: req.Reason, CommandKey: req.CommandID,
			})
			if err != nil {
				return CommandResult{}, err
			}
			details["stored_id"] = card.ID
			return CommandResult{Message: "payment card saved", Details: details}, nil
		})
}

// DeletePaymentCardRequest — удаление рабочего реквизита.
type DeletePaymentCardRequest struct {
	CommandMeta
	ID int64 `json:"id"`
}

// DeletePaymentCard удаляет реквизит: оплаты этой картой перестают приниматься.
func (s *Service) DeletePaymentCard(ctx context.Context, req DeletePaymentCardRequest) (CommandResult, error) {
	if s == nil || s.paymentCards == nil {
		return CommandResult{}, fmt.Errorf("admin payment cards dependency is not configured")
	}
	if req.ID <= 0 {
		return CommandResult{}, domain.ErrPaymentCardNotFound
	}
	details := map[string]any{"id": req.ID}
	return s.runCommand(ctx, req.CommandMeta, ActionDeletePaymentCard, 0, domain.Peer{}, req,
		func() (CommandResult, error) {
			if req.DryRun {
				return CommandResult{Message: "payment card delete validated", Details: details}, nil
			}
			deleted, err := s.paymentCards.DeleteCard(ctx, req.ID)
			if err != nil {
				return CommandResult{}, err
			}
			details["deleted"] = deleted
			return CommandResult{Message: "payment card deleted", Details: details}, nil
		})
}

// UpsertStarsPurchaseOptionRequest — вариант покупки звёзд (количество и цена).
type UpsertStarsPurchaseOptionRequest struct {
	CommandMeta
	Kind            string                                `json:"kind"`
	Stars           int64                                 `json:"stars"`
	Currency        string                                `json:"currency"`
	Amount          int64                                 `json:"amount"`
	YearlyBoosts    int                                   `json:"yearly_boosts"`
	Winners         []domain.StarsGiveawayWinnersOption   `json:"winners"`
	Enabled         bool                                  `json:"enabled"`
	SortOrder       int                                   `json:"sort_order"`
	ExpectedVersion int64                                 `json:"expected_version"`
}

// UpsertStarsPurchaseOption записывает один вариант покупки звёзд.
func (s *Service) UpsertStarsPurchaseOption(ctx context.Context, req UpsertStarsPurchaseOptionRequest) (CommandResult, error) {
	if s == nil || s.paymentCards == nil {
		return CommandResult{}, fmt.Errorf("admin payment cards dependency is not configured")
	}
	kind := domain.StarsPurchaseOptionKind(strings.TrimSpace(req.Kind))
	upsert := domain.StarsPurchaseOptionUpsertRequest{
		Kind: kind, Stars: req.Stars, Currency: strings.ToUpper(strings.TrimSpace(req.Currency)),
		Amount: req.Amount, YearlyBoosts: req.YearlyBoosts, Winners: req.Winners,
		Enabled: req.Enabled, SortOrder: req.SortOrder, ExpectedVersion: req.ExpectedVersion,
		ActorUserID: premiumAdminActorID(req.Actor), Date: int(s.now().Unix()),
		Reason: req.Reason, CommandKey: req.CommandID,
	}
	option := domain.StarsPurchaseOption{
		Kind: kind, Stars: upsert.Stars, Currency: upsert.Currency, Amount: upsert.Amount,
		YearlyBoosts: upsert.YearlyBoosts, Winners: upsert.Winners, Enabled: upsert.Enabled,
		SortOrder: upsert.SortOrder,
	}
	if !option.Valid() {
		return CommandResult{}, domain.ErrStarsOptionInvalid
	}
	details := map[string]any{
		"kind": string(kind), "stars": req.Stars, "currency": upsert.Currency,
		"amount": req.Amount, "yearly_boosts": req.YearlyBoosts, "enabled": req.Enabled,
		"sort_order": req.SortOrder, "winners": len(req.Winners),
	}
	return s.runCommand(ctx, req.CommandMeta, ActionUpsertStarsOption, 0, domain.Peer{}, req,
		func() (CommandResult, error) {
			if req.DryRun {
				return CommandResult{Message: "stars purchase option validated", Details: details}, nil
			}
			saved, err := s.paymentCards.UpsertStarsPurchaseOption(ctx, upsert)
			if err != nil {
				return CommandResult{}, err
			}
			details["version"] = saved.Version
			return CommandResult{Message: "stars purchase option saved", Details: details}, nil
		})
}

// DeleteStarsPurchaseOptionRequest — удаление варианта (возврат к умолчанию).
type DeleteStarsPurchaseOptionRequest struct {
	CommandMeta
	Kind     string `json:"kind"`
	Stars    int64  `json:"stars"`
	Currency string `json:"currency"`
}

// DeleteStarsPurchaseOption удаляет вариант: RPC вернёт встроенное значение.
func (s *Service) DeleteStarsPurchaseOption(ctx context.Context, req DeleteStarsPurchaseOptionRequest) (CommandResult, error) {
	if s == nil || s.paymentCards == nil {
		return CommandResult{}, fmt.Errorf("admin payment cards dependency is not configured")
	}
	kind := domain.StarsPurchaseOptionKind(strings.TrimSpace(req.Kind))
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if !kind.Valid() || req.Stars <= 0 || len(currency) != 3 {
		return CommandResult{}, domain.ErrStarsOptionInvalid
	}
	details := map[string]any{"kind": string(kind), "stars": req.Stars, "currency": currency}
	return s.runCommand(ctx, req.CommandMeta, ActionDeleteStarsOption, 0, domain.Peer{}, req,
		func() (CommandResult, error) {
			if req.DryRun {
				return CommandResult{Message: "stars purchase option delete validated", Details: details}, nil
			}
			deleted, err := s.paymentCards.DeleteStarsPurchaseOption(ctx, kind, req.Stars, currency)
			if err != nil {
				return CommandResult{}, err
			}
			details["deleted"] = deleted
			return CommandResult{Message: "stars purchase option deleted", Details: details}, nil
		})
}
