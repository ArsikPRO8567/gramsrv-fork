package memory

// Раунд 56: in-memory fake рабочих реквизитов карт, сохранённых реквизитов и
// вариантов покупки звёзд для RPC-тестов.

import (
	"context"
	"sort"
	"strings"
	"sync"

	"telesrv/internal/domain"
)

type PaymentCardsStore struct {
	mu         sync.Mutex
	cards      []domain.PaymentCardCredential
	nextCardID int64
	saved      map[int64][]domain.SavedPaymentCredential
	options    []domain.StarsPurchaseOption
}

func NewPaymentCardsStore() *PaymentCardsStore {
	return &PaymentCardsStore{nextCardID: 1, saved: make(map[int64][]domain.SavedPaymentCredential)}
}

// SeedCard добавляет рабочий реквизит (номер нормализуется).
func (s *PaymentCardsStore) SeedCard(card domain.PaymentCardCredential) domain.PaymentCardCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	card.ID = s.nextCardID
	s.nextCardID++
	card.CardNumber = domain.NormalizeCardNumber(card.CardNumber)
	s.cards = append(s.cards, card)
	return card
}

func (s *PaymentCardsStore) ListCards(ctx context.Context) ([]domain.PaymentCardCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.PaymentCardCredential(nil), s.cards...), nil
}

func (s *PaymentCardsStore) ListEnabledCards(ctx context.Context) ([]domain.PaymentCardCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.PaymentCardCredential, 0, len(s.cards))
	for _, card := range s.cards {
		if card.Enabled {
			out = append(out, card)
		}
	}
	return out, nil
}

func (s *PaymentCardsStore) UpsertCard(ctx context.Context, req domain.PaymentCardCredentialUpsertRequest) (domain.PaymentCardCredential, error) {
	number := domain.NormalizeCardNumber(req.CardNumber)
	if !domain.ValidCardNumber(number) {
		return domain.PaymentCardCredential{}, domain.ErrPaymentCardInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.ID <= 0 {
		card := domain.PaymentCardCredential{
			ID: s.nextCardID, Label: req.Label, CardNumber: number,
			ExpiryMonth: req.ExpiryMonth, ExpiryYear: req.ExpiryYear, CVC: req.CVC,
			Enabled: req.Enabled, CreatedAt: req.Date, UpdatedAt: req.Date,
		}
		s.nextCardID++
		s.cards = append(s.cards, card)
		return card, nil
	}
	for i := range s.cards {
		if s.cards[i].ID == req.ID {
			s.cards[i].Label = req.Label
			s.cards[i].CardNumber = number
			s.cards[i].ExpiryMonth = req.ExpiryMonth
			s.cards[i].ExpiryYear = req.ExpiryYear
			s.cards[i].CVC = req.CVC
			s.cards[i].Enabled = req.Enabled
			s.cards[i].UpdatedAt = req.Date
			return s.cards[i], nil
		}
	}
	return domain.PaymentCardCredential{}, domain.ErrPaymentCardNotFound
}

func (s *PaymentCardsStore) CardByID(ctx context.Context, id int64) (domain.PaymentCardCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, card := range s.cards {
		if card.ID == id {
			return card, nil
		}
	}
	return domain.PaymentCardCredential{}, domain.ErrPaymentCardNotFound
}

func (s *PaymentCardsStore) DeleteCard(ctx context.Context, id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cards {
		if s.cards[i].ID == id {
			s.cards = append(s.cards[:i], s.cards[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (s *PaymentCardsStore) SaveCredential(ctx context.Context, userID int64, credentialID, title, cardNumber string, date int) (domain.SavedPaymentCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	credential := domain.SavedPaymentCredential{
		UserID: userID, CredentialID: credentialID, Title: title,
		CardNumber: domain.NormalizeCardNumber(cardNumber), CreatedAt: date,
	}
	list := s.saved[userID]
	for i := range list {
		if list[i].CredentialID == credentialID {
			list[i] = credential
			return credential, nil
		}
	}
	s.saved[userID] = append(list, credential)
	return credential, nil
}

func (s *PaymentCardsStore) ListSavedCredentials(ctx context.Context, userID int64) ([]domain.SavedPaymentCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.SavedPaymentCredential(nil), s.saved[userID]...), nil
}

func (s *PaymentCardsStore) SavedCredential(ctx context.Context, userID int64, credentialID string) (domain.SavedPaymentCredential, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, credential := range s.saved[userID] {
		if credential.CredentialID == credentialID {
			return credential, true, nil
		}
	}
	return domain.SavedPaymentCredential{}, false, nil
}

func (s *PaymentCardsStore) DeleteSavedCredentials(ctx context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.saved, userID)
	return nil
}

func (s *PaymentCardsStore) StarsPurchaseOptions(ctx context.Context) ([]domain.StarsPurchaseOption, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]domain.StarsPurchaseOption(nil), s.options...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].SortOrder < out[j].SortOrder })
	return out, nil
}

func (s *PaymentCardsStore) UpsertStarsPurchaseOption(ctx context.Context, req domain.StarsPurchaseOptionUpsertRequest) (domain.StarsPurchaseOption, error) {
	option := domain.StarsPurchaseOption{
		Kind: req.Kind, Stars: req.Stars, Currency: strings.ToUpper(req.Currency), Amount: req.Amount,
		YearlyBoosts: req.YearlyBoosts, Winners: req.Winners, Enabled: req.Enabled,
		SortOrder: req.SortOrder, Version: 1,
	}
	if !option.Valid() {
		return domain.StarsPurchaseOption{}, domain.ErrStarsOptionInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.options {
		if s.options[i].Kind == req.Kind && s.options[i].Stars == req.Stars && s.options[i].Currency == option.Currency {
			s.options[i] = option
			s.options[i].Version++
			return s.options[i], nil
		}
	}
	s.options = append(s.options, option)
	return option, nil
}

func (s *PaymentCardsStore) DeleteStarsPurchaseOption(ctx context.Context, kind domain.StarsPurchaseOptionKind, stars int64, currency string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.options {
		if s.options[i].Kind == kind && s.options[i].Stars == stars && s.options[i].Currency == strings.ToUpper(currency) {
			s.options = append(s.options[:i], s.options[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

var _ interface {
	ListCards(ctx context.Context) ([]domain.PaymentCardCredential, error)
	ListEnabledCards(ctx context.Context) ([]domain.PaymentCardCredential, error)
} = (*PaymentCardsStore)(nil)
