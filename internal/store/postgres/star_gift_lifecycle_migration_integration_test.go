package postgres

import (
        "os"
        "testing"
)

func TestStarGiftLifecycleMigrationsApply(t *testing.T) {
        dsn := os.Getenv("TELESRV_TEST_POSTGRES_DSN")
        if dsn == "" {
                t.Skip("set TELESRV_TEST_POSTGRES_DSN to run postgres integration test")
        }
        status, err := MigrateAndStatus(dsn)
        if err != nil {
                t.Fatalf("migrate star gift lifecycle schema: %v", err)
        }
        // Раунд 47: головная версия цепочки — 0202 (нормализация saved флага
        // messageActionStarGift). Обновляется вместе с каждой новой миграцией.
        // Раунд 56: 0205 — популярные боты (bots.getPopularAppBots).
        // Раунд 59: 0209 — kind='premium_giveaway' в shape-констрейнтах
        // stars_purchase_forms / stars_purchase_commands. Раунд 60: 0210 —
        // channel_prepaid_giveaways (предоплаченные розыгрыши канала),
        // 0211 — premium_gift_codes (система гифткодов команды /premium).
        // Раунд 64: 0212 — пиры «от»/«для» (user/channel) и флаг as_prize; 0213 — channel_giveaways
        // у premium_gift_codes. 0214 — флаг factchecker в users (право
        // управления факт-чеками постов каналов); 0215 — таблица
        // channel_message_fact_checks (факт-чеки постов каналов).
        // Раунд 68: 0219 — расширенные параметры заморозки
        // (users.phone_number_banned + account_restrictions
        // reset_sessions/block_phone_login/show_badge).
        if status.Dirty || status.Empty || status.Version != 219 {
                t.Fatalf("migration status = %+v, want clean version 219", status)
        }
}
