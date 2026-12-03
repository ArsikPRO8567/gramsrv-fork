// Package store — гифткоды Premium и рабочие реквизиты карт (раунд 56).
package store

import (
	"context"

	"telesrv/internal/domain"
)

// GiftCodesStore — жизненный цикл гифткодов: выпуск (розыгрыш/админ),
// проверка (payments.checkGiftCode) и активация (payments.applyGiftCode).
// Активация разрешена только пользователям и служебным ботам.
type GiftCodesStore interface {
	// CreateGiftCode выпускает код с указанным slug (идемпотентно по slug).
	CreateGiftCode(ctx context.Context, code domain.GiftCode) (domain.GiftCode, error)
	// GiftCode читает код по slug.
	GiftCode(ctx context.Context, slug string) (domain.GiftCode, bool, error)
	// UseGiftCode активирует код: переводит в used, фиксирует владельца и
	// продлевает premium_expires_at пользователя на Days дней.
	UseGiftCode(ctx context.Context, slug string, userID int64, now int) (domain.GiftCode, domain.User, error)
	// ListGiftCodes — последние выпущенные коды (админ-диагностика).
	ListGiftCodes(ctx context.Context, limit int) ([]domain.GiftCode, error)
}

// PaymentCardsStore — рабочие реквизиты карт (админка) и сохранённые
// реквизиты пользователей.
type PaymentCardsStore interface {
	ListCards(ctx context.Context) ([]domain.PaymentCardCredential, error)
	ListEnabledCards(ctx context.Context) ([]domain.PaymentCardCredential, error)
	UpsertCard(ctx context.Context, req domain.PaymentCardCredentialUpsertRequest) (domain.PaymentCardCredential, error)
	CardByID(ctx context.Context, id int64) (domain.PaymentCardCredential, error)
	DeleteCard(ctx context.Context, id int64) (bool, error)
	SaveCredential(ctx context.Context, userID int64, credentialID, title, cardNumber string, date int) (domain.SavedPaymentCredential, error)
	ListSavedCredentials(ctx context.Context, userID int64) ([]domain.SavedPaymentCredential, error)
	SavedCredential(ctx context.Context, userID int64, credentialID string) (domain.SavedPaymentCredential, bool, error)
	DeleteSavedCredentials(ctx context.Context, userID int64) error
	// Звёздные варианты покупки (kind, stars, price).
	StarsPurchaseOptions(ctx context.Context) ([]domain.StarsPurchaseOption, error)
	UpsertStarsPurchaseOption(ctx context.Context, req domain.StarsPurchaseOptionUpsertRequest) (domain.StarsPurchaseOption, error)
	DeleteStarsPurchaseOption(ctx context.Context, kind domain.StarsPurchaseOptionKind, stars int64, currency string) (bool, error)
}
