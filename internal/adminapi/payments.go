package adminapi

// Раунд 56: HTTP-эндпоинты админ-панели для оплаты — рабочие реквизиты карт
// и настраиваемые варианты покупки звёзд («Звёзды и Premium»).

import (
	"context"
	"net/http"

	"telesrv/internal/admin"
)

// paymentCardsService — подмножество admin.Service для оплаты.
type paymentCardsService interface {
	UpsertPaymentCard(ctx context.Context, req admin.UpsertPaymentCardRequest) (admin.CommandResult, error)
	DeletePaymentCard(ctx context.Context, req admin.DeletePaymentCardRequest) (admin.CommandResult, error)
	UpsertStarsPurchaseOption(ctx context.Context, req admin.UpsertStarsPurchaseOptionRequest) (admin.CommandResult, error)
	DeleteStarsPurchaseOption(ctx context.Context, req admin.DeleteStarsPurchaseOptionRequest) (admin.CommandResult, error)
}

func (s *Server) handleUpsertPaymentCard(w http.ResponseWriter, r *http.Request) {
	var req admin.UpsertPaymentCardRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.applyVerificationPrincipal(r, &req.CommandMeta)
	service, ok := s.svc.(paymentCardsService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "payment card management is not configured")
		return
	}
	result, err := service.UpsertPaymentCard(r.Context(), req)
	writeCommandResult(w, result, err)
}

func (s *Server) handleDeletePaymentCard(w http.ResponseWriter, r *http.Request) {
	var req admin.DeletePaymentCardRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.applyVerificationPrincipal(r, &req.CommandMeta)
	service, ok := s.svc.(paymentCardsService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "payment card management is not configured")
		return
	}
	result, err := service.DeletePaymentCard(r.Context(), req)
	writeCommandResult(w, result, err)
}

func (s *Server) handleUpsertStarsOption(w http.ResponseWriter, r *http.Request) {
	var req admin.UpsertStarsPurchaseOptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.applyVerificationPrincipal(r, &req.CommandMeta)
	service, ok := s.svc.(paymentCardsService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "stars purchase options are not configured")
		return
	}
	result, err := service.UpsertStarsPurchaseOption(r.Context(), req)
	writeCommandResult(w, result, err)
}

func (s *Server) handleDeleteStarsOption(w http.ResponseWriter, r *http.Request) {
	var req admin.DeleteStarsPurchaseOptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.applyVerificationPrincipal(r, &req.CommandMeta)
	service, ok := s.svc.(paymentCardsService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "stars purchase options are not configured")
		return
	}
	result, err := service.DeleteStarsPurchaseOption(r.Context(), req)
	writeCommandResult(w, result, err)
}
