package channels

// Раунд 61: прокси-методы предоплаченных розыгрышей канала (prepaidGiveaway /
// prepaidStarsGiveaway). Хранилище объявляет их как необязательную
// возможность (postgres ChannelStore), поэтому сам Service реализует те же
// методы через проверку возможности — так интерфейсные проверки админки
// (admin.PrepaidGiveawayService) и RPC (prepaidGiveawayChannelStore,
// GetPrepaidGiveawayByID) выполняются и при прокидывании в депсы
// channelapp.Service, а не сырого хранилища. Раунд 60 пропустил эти
// прокси — админка отвечала «prepaid giveaways are not configured», а
// boostsStatus не показывал prepaid_giveaways.

import (
	"context"

	"telesrv/internal/domain"
)

// prepaidGiveawayStore — необязательная возможность хранилища каналов.
type prepaidGiveawayStore interface {
	CreatePrepaidGiveaway(ctx context.Context, giveaway domain.ChannelPrepaidGiveaway) (domain.ChannelPrepaidGiveaway, error)
	ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error)
	GetPrepaidGiveawayByID(ctx context.Context, giveawayID int64) (domain.ChannelPrepaidGiveaway, error)
}

// CreatePrepaidGiveaway создаёт предоплаченный розыгрыш канала (админка).
func (s *Service) CreatePrepaidGiveaway(ctx context.Context, giveaway domain.ChannelPrepaidGiveaway) (domain.ChannelPrepaidGiveaway, error) {
	store, ok := s.channels.(prepaidGiveawayStore)
	if !ok {
		return domain.ChannelPrepaidGiveaway{}, domain.ErrPrepaidGiveawayUnavailable
	}
	return store.CreatePrepaidGiveaway(ctx, giveaway)
}

// ListPrepaidGiveaways — список предоплаченных розыгрышей канала.
func (s *Service) ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error) {
	store, ok := s.channels.(prepaidGiveawayStore)
	if !ok {
		return nil, domain.ErrPrepaidGiveawayUnavailable
	}
	return store.ListPrepaidGiveaways(ctx, channelID, status, limit)
}

// GetPrepaidGiveawayByID — одна запись по giveaway_id (запуск из клиента).
func (s *Service) GetPrepaidGiveawayByID(ctx context.Context, giveawayID int64) (domain.ChannelPrepaidGiveaway, error) {
	store, ok := s.channels.(prepaidGiveawayStore)
	if !ok {
		return domain.ChannelPrepaidGiveaway{}, domain.ErrPrepaidGiveawayUnavailable
	}
	return store.GetPrepaidGiveawayByID(ctx, giveawayID)
}
