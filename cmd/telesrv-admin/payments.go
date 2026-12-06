package main

// Раунд 56: эндпоинты админ-панели для оплаты.
//
// Чтение — напрямую из БД (readStore): список рабочих реквизитов карт и
// настроенных вариантов покупки звёзд. Запись — через внутренний Admin API
// (команды payments.card.*, stars.option.*) с dry-run → confirm.

import (
	"net/http"

	"telesrv/internal/admin"
	"telesrv/internal/domain"
)

func domainStarsWinner(users int, perUserStars int64) domain.StarsGiveawayWinnersOption {
	return domain.StarsGiveawayWinnersOption{Users: users, PerUserStars: perUserStars}
}

// ---- чтение ----

func (s *server) handlePaymentCardsAPI(w http.ResponseWriter, r *http.Request) {
	cards, err := s.read.ListPaymentCards(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

func (s *server) handleStarsOptionsAPI(w http.ResponseWriter, r *http.Request) {
	options, err := s.read.ListStarsPurchaseOptions(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": options})
}

// ---- команды ----

type paymentCardAPIRequest struct {
	CommandID   string `json:"command_id"`
	Reason      string `json:"reason"`
	Confirm     bool   `json:"confirm"`
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	CardNumber  string `json:"card_number"`
	ExpiryMonth int    `json:"expiry_month"`
	ExpiryYear  int    `json:"expiry_year"`
	CVC         string `json:"cvc"`
	Enabled     bool   `json:"enabled"`
}

func (s *server) handleUpsertPaymentCardAPI(w http.ResponseWriter, r *http.Request) {
	var body paymentCardAPIRequest
	if !decodeAction(w, r, &body) {
		return
	}
	req := admin.UpsertPaymentCardRequest{
		CommandMeta: s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "payment-card"),
		ID:          body.ID, Label: body.Label, CardNumber: body.CardNumber,
		ExpiryMonth: body.ExpiryMonth, ExpiryYear: body.ExpiryYear,
		CVC: body.CVC, Enabled: body.Enabled,
	}
	result, err := s.callAdminAPI(r.Context(), "/v1/payments/cards/upsert", req)
	writeCommandResultAPI(w, result, err)
}

type deletePaymentCardAPIRequest struct {
	CommandID string `json:"command_id"`
	Reason    string `json:"reason"`
	Confirm   bool   `json:"confirm"`
	ID        int64  `json:"id"`
}

func (s *server) handleDeletePaymentCardAPI(w http.ResponseWriter, r *http.Request) {
	var body deletePaymentCardAPIRequest
	if !decodeAction(w, r, &body) {
		return
	}
	req := admin.DeletePaymentCardRequest{
		CommandMeta: s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "payment-card"),
		ID:          body.ID,
	}
	result, err := s.callAdminAPI(r.Context(), "/v1/payments/cards/delete", req)
	writeCommandResultAPI(w, result, err)
}

type starsOptionAPIRequest struct {
	CommandID    string `json:"command_id"`
	Reason       string `json:"reason"`
	Confirm      bool   `json:"confirm"`
	Kind         string `json:"kind"`
	Stars        int64  `json:"stars"`
	Currency     string `json:"currency"`
	Amount       int64  `json:"amount"`
	YearlyBoosts int    `json:"yearly_boosts"`
	Winners      []struct {
		Users        int   `json:"users"`
		PerUserStars int64 `json:"per_user_stars"`
	} `json:"winners"`
	Enabled         bool  `json:"enabled"`
	SortOrder       int   `json:"sort_order"`
	ExpectedVersion int64 `json:"expected_version"`
}

func (s *server) handleUpsertStarsOptionAPI(w http.ResponseWriter, r *http.Request) {
	var body starsOptionAPIRequest
	if !decodeAction(w, r, &body) {
		return
	}
	req := admin.UpsertStarsPurchaseOptionRequest{
		CommandMeta: s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "stars-option"),
		Kind:        body.Kind, Stars: body.Stars, Currency: body.Currency,
		Amount: body.Amount, YearlyBoosts: body.YearlyBoosts,
		Enabled: body.Enabled, SortOrder: body.SortOrder,
		ExpectedVersion: body.ExpectedVersion,
	}
	for _, winner := range body.Winners {
		req.Winners = append(req.Winners, domainStarsWinner(winner.Users, winner.PerUserStars))
	}
	result, err := s.callAdminAPI(r.Context(), "/v1/stars/options/upsert", req)
	writeCommandResultAPI(w, result, err)
}

type deleteStarsOptionAPIRequest struct {
	CommandID string `json:"command_id"`
	Reason    string `json:"reason"`
	Confirm   bool   `json:"confirm"`
	Kind      string `json:"kind"`
	Stars     int64  `json:"stars"`
	Currency  string `json:"currency"`
}

func (s *server) handleDeleteStarsOptionAPI(w http.ResponseWriter, r *http.Request) {
	var body deleteStarsOptionAPIRequest
	if !decodeAction(w, r, &body) {
		return
	}
	req := admin.DeleteStarsPurchaseOptionRequest{
		CommandMeta: s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "stars-option"),
		Kind:        body.Kind, Stars: body.Stars, Currency: body.Currency,
	}
	result, err := s.callAdminAPI(r.Context(), "/v1/stars/options/delete", req)
	writeCommandResultAPI(w, result, err)
}
