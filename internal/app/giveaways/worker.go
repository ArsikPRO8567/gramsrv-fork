// Package giveaways — воркер розыгрышей (раунд 56).
//
// Периодически завершает кампании с истёкшим дедлайном:
//   - розыгрыши звёзд (stars_giveaways): победители получают звёзды,
//     невостребованные — возврат организатору, в канал публикуются итоги;
//   - розыгрыши Premium (premium_giveaways): победители получают гифткоды
//     и сервисное сообщение messageActionGiftCode, невостребованные призы —
//     гифткоды владельцу канала.
//
// Кампания атомарно захватывается (state='active' → 'completed') в момент
// розыгрыша, поэтому повторный запуск воркера не разыгрывает её дважды.
package giveaways

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// Store — минимальный интерфейс агрегата покупок для розыгрыша.
type Store interface {
	CompleteDueStarsGiveaways(ctx context.Context, now, limit int) (int, error)
	CompleteDuePremiumGiveaways(ctx context.Context, now, limit int) (int, error)
}

// Worker периодически разыгрывает победителей в истёкших кампаниях.
type Worker struct {
	store    Store
	logger   *zap.Logger
	interval time.Duration
	batch    int
}

// NewWorker создаёт воркер розыгрышей.
func NewWorker(store Store, logger *zap.Logger, interval time.Duration, batch int) *Worker {
	if logger == nil {
		logger = zap.NewNop()
	}
	if interval <= 0 {
		interval = time.Minute
	}
	if batch <= 0 {
		batch = 20
	}
	return &Worker{store: store, logger: logger, interval: interval, batch: batch}
}

// Run запускает цикл до отмены контекста.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	w.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	now := int(time.Now().Unix())
	starred, err := w.store.CompleteDueStarsGiveaways(ctx, now, w.batch)
	if err != nil {
		w.logger.Warn("stars giveaway draw failed", zap.Error(err))
	} else if starred > 0 {
		w.logger.Info("stars giveaways completed", zap.Int("count", starred))
	}
	premium, err := w.store.CompleteDuePremiumGiveaways(ctx, now, w.batch)
	if err != nil {
		w.logger.Warn("premium giveaway draw failed", zap.Error(err))
	} else if premium > 0 {
		w.logger.Info("premium giveaways completed", zap.Int("count", premium))
	}
}
