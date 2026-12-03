package postgres

// Раунд 56: популярные боты — миграция 0205 (bots.monthly_users /
// bots.is_popular_bot), SetBotPopularity и PopularBots (источник списка
// bots.getPopularAppBots).

import (
	"context"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestBotPopularityStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	users := NewUserStore(pool)
	bots := NewBotStore(pool)

	suffix := time.Now().UnixNano() % 1_000_000_000
	owner, err := users.Create(ctx, domain.User{AccessHash: 9, Phone: fmt.Sprintf("1667%d", suffix), FirstName: "PopularOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID) })

	created := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		username := fmt.Sprintf("popular%d_%d", suffix, i)
		u, _, err := bots.CreateBotAccount(ctx, domain.User{
			AccessHash: int64(91 + i), Username: username, FirstName: "Popular", Bot: true,
		}, domain.BotProfile{BotUserID: 0, OwnerUserID: owner.ID, Description: ""})
		if err != nil {
			t.Fatalf("create bot %d: %v", i, err)
		}
		created = append(created, u.ID)
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, "DELETE FROM bots WHERE bot_user_id = ANY($1::bigint[])", created)
			_, _ = pool.Exec(ctx, "DELETE FROM peer_usernames WHERE peer_type = 'user' AND peer_id = ANY($1::bigint[])", created)
		})
	}

	// Дефолты миграции 0205: 0 пользователей, флаг снят.
	for _, id := range created {
		popularity, found, err := bots.BotPopularity(ctx, id)
		if err != nil || !found {
			t.Fatalf("bot %d popularity found=%v err=%v", id, found, err)
		}
		if popularity.MonthlyUsers != 0 || popularity.Popular {
			t.Fatalf("bot %d default popularity = %+v, want zero/false", id, popularity)
		}
	}

	// Обновление: аудитория + флаг; 0205-список сортируется по аудитории.
	want := map[int64]domain.BotPopularity{
		created[0]: {MonthlyUsers: 5000, Popular: true},
		created[1]: {MonthlyUsers: 1200, Popular: true},
		created[2]: {MonthlyUsers: 0, Popular: false},
	}
	for id, w := range want {
		if _, err := bots.SetBotPopularity(ctx, id, w.MonthlyUsers, w.Popular); err != nil {
			t.Fatalf("set popularity %d: %v", id, err)
		}
		got, found, err := bots.BotPopularity(ctx, id)
		if err != nil || !found {
			t.Fatalf("read popularity %d: found=%v err=%v", id, found, err)
		}
		if got != w {
			t.Fatalf("bot %d popularity = %+v, want %+v", id, got, w)
		}
	}

	page, err := bots.PopularBots(ctx, 0, 10)
	if err != nil {
		t.Fatalf("popular bots: %v", err)
	}
	if len(page) < 2 {
		t.Fatalf("popular bots = %d, want >= 2 (own rows plus possible seeds)", len(page))
	}
	// Своя пара должна идти первой (5000, затем 1200); сортировка — по аудитории по убыванию.
	if page[0].BotUserID != created[0] || page[0].MonthlyUsers != 5000 {
		t.Fatalf("top popular bot = %+v, want %d/5000", page[0], created[0])
	}
	if page[1].BotUserID != created[1] || page[1].MonthlyUsers != 1200 {
		t.Fatalf("second popular bot = %+v, want %d/1200", page[1], created[1])
	}

	// Пагинация по смещению.
	paged, err := bots.PopularBots(ctx, 1, 1)
	if err != nil {
		t.Fatalf("popular bots page 2: %v", err)
	}
	if len(paged) != 1 || paged[0].BotUserID != created[1] {
		t.Fatalf("paged popular bots = %+v, want single row %d", paged, created[1])
	}

	// Несуществующий бот — ErrBotNotFound.
	if _, err := bots.SetBotPopularity(ctx, 9_000_000_000_001, 10, true); err == nil {
		t.Fatalf("set popularity for absent bot: want error")
	}
}
