package rpc

// Раунд 56: bots.getPopularAppBots — список популярных ботов из таблицы bots
// (флаг is_popular_bot, сортировка по месячной аудитории).

import (
	"context"
	"strconv"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

type popularBotsFake struct {
	BotsService
	rows []domain.PopularBot
}

func (f *popularBotsFake) PopularBots(_ context.Context, offset, limit int) ([]domain.PopularBot, error) {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(f.rows) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.rows) {
		end = len(f.rows)
	}
	return append([]domain.PopularBot(nil), f.rows[offset:end]...), nil
}

func TestOnBotsGetPopularAppBotsPagesByOffset(t *testing.T) {
	router := &Router{deps: Deps{Bots: &popularBotsFake{rows: []domain.PopularBot{
		{BotUserID: 300, MonthlyUsers: 5000},
		{BotUserID: 200, MonthlyUsers: 1200},
		{BotUserID: 100, MonthlyUsers: 10},
	}}}}
	ctx := WithUserID(context.Background(), 900000001)

	out, err := router.onBotsGetPopularAppBots(ctx, &tg.BotsGetPopularAppBotsRequest{Offset: "", Limit: 2})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if len(out.Users) != 0 {
		// Юнит-среда без кэша пользователей: пиров нет, но пагинация обязана работать.
		t.Fatalf("users = %d, want 0 (no user cache in unit env)", len(out.Users))
	}
	if next, ok := out.GetNextOffset(); !ok || next != "2" {
		t.Fatalf("next_offset = %q ok=%v, want \"2\"", next, ok)
	}

	out, err = router.onBotsGetPopularAppBots(ctx, &tg.BotsGetPopularAppBotsRequest{Offset: "2", Limit: 2})
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if _, ok := out.GetNextOffset(); ok {
		t.Fatalf("last page must not carry next_offset")
	}
}

func TestOnBotsGetPopularAppBotsWithoutStore(t *testing.T) {
	// deps.Bots без PopularBots (memory-стор): пустой ответ без ошибки.
	router := &Router{deps: Deps{Bots: &revenueStatsBots{}}}
	ctx := WithUserID(context.Background(), 900000001)
	out, err := router.onBotsGetPopularAppBots(ctx, &tg.BotsGetPopularAppBotsRequest{Limit: 20})
	if err != nil {
		t.Fatalf("absent store: %v", err)
	}
	if len(out.Users) != 0 {
		t.Fatalf("users = %d, want empty", len(out.Users))
	}
	if _, ok := out.GetNextOffset(); ok {
		t.Fatalf("empty result must not carry next_offset")
	}
	if _, err := router.onBotsGetPopularAppBots(ctx, &tg.BotsGetPopularAppBotsRequest{Offset: strconv.Itoa(-1), Limit: 0}); err != nil {
		t.Fatalf("degenerate request: %v", err)
	}
}
