package main

// Раунд 60: предоплаченные розыгрыши канала (prepaidGiveaway /
// prepaidStarsGiveaway) в админ-панели.
//
// Чтение — напрямую из БД (readStore): список записей канала. Создание — через
// внутренний Admin API (/v1/channels/prepaid-giveaways/create, dry-run →
// confirm). Запуск выполняют администраторы канала в клиенте через
// payments.launchPrepaidGiveaway (список доступных приходит в
// premium.boostsStatus.prepaid_giveaways).

import (
        "context"
        "fmt"
        "net/http"
        "strconv"
        "strings"

        "telesrv/internal/admin"
        "telesrv/internal/domain"
)

// prepaidGiveawayRow — запись предоплаченного розыгрыша для панели.
type prepaidGiveawayRow = domain.ChannelPrepaidGiveaway

// ListChannelPrepaidGiveaways возвращает записи канала (новые сначала).
func (s *readStore) ListChannelPrepaidGiveaways(ctx context.Context, channelID int64) ([]prepaidGiveawayRow, error) {
        rows, err := s.pool.Query(ctx, `
SELECT id, giveaway_id, channel_id, kind, months, quantity, stars, boosts, status,
        created_by, EXTRACT(epoch FROM created_at)::bigint,
        COALESCE(launched_by, 0), COALESCE(EXTRACT(epoch FROM launched_at), 0)::bigint,
        COALESCE(launch_message_id, 0)
FROM channel_prepaid_giveaways
WHERE channel_id = $1
ORDER BY id DESC
LIMIT 200`, channelID)
        if err != nil {
                return nil, fmt.Errorf("list prepaid giveaways: %w", err)
        }
        defer rows.Close()
        out := make([]prepaidGiveawayRow, 0, 4)
        for rows.Next() {
                var g domain.ChannelPrepaidGiveaway
                var kind, status string
                if err := rows.Scan(&g.ID, &g.GiveawayID, &g.ChannelID, &kind, &g.Months, &g.Quantity,
                        &g.Stars, &g.Boosts, &status, &g.CreatedBy, &g.CreatedAt,
                        &g.LaunchedBy, &g.LaunchedAt, &g.LaunchMessageID); err != nil {
                        return nil, fmt.Errorf("scan prepaid giveaway: %w", err)
                }
                g.Kind = domain.PrepaidGiveawayKind(kind)
                g.Status = domain.PrepaidGiveawayStatus(status)
                out = append(out, g)
        }
        return out, rows.Err()
}

func (s *server) handlePrepaidGiveawaysAPI(w http.ResponseWriter, r *http.Request) {
        // Раунд 61: идентификатор канала приходит путём маршрута
        // GET /api/channels/{id}/prepaid-giveaways (именно так его присылает
        // панель: api.prepaidGiveaways(channelID)). Ранее обработчик читал
        // query-параметр channel_id и всегда отвечал «channel_id is required».
        // Query-параметр оставлен как fallback для старых вызовов.
        raw := strings.TrimSpace(r.PathValue("id"))
        if raw == "" {
                raw = strings.TrimSpace(r.URL.Query().Get("channel_id"))
        }
        channelID, err := strconv.ParseInt(raw, 10, 64)
        if err != nil || channelID <= 0 {
                writeAPIError(w, http.StatusBadRequest, "channel_id is required")
                return
        }
        giveaways, err := s.read.ListChannelPrepaidGiveaways(r.Context(), channelID)
        if err != nil {
                writeAPIError(w, http.StatusInternalServerError, err.Error())
                return
        }
        writeJSON(w, http.StatusOK, map[string]any{"giveaways": giveaways})
}

type prepaidGiveawayAPIRequest struct {
        CommandID string `json:"command_id"`
        Reason    string `json:"reason"`
        Confirm   bool   `json:"confirm"`
        ChannelID int64  `json:"channel_id"`
        Kind      string `json:"kind"`
        Months    int    `json:"months"`
        Stars     int64  `json:"stars"`
        Quantity  int    `json:"quantity"`
        Boosts    int    `json:"boosts"`
}

func (s *server) handleCreatePrepaidGiveawayAPI(w http.ResponseWriter, r *http.Request) {
        var body prepaidGiveawayAPIRequest
        if !decodeAction(w, r, &body) {
                return
        }
        req := admin.CreatePrepaidGiveawayRequest{
                CommandMeta: s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "prepaid-giveaway"),
                ChannelID:   body.ChannelID, Kind: body.Kind, Months: body.Months,
                Stars: body.Stars, Quantity: body.Quantity, Boosts: body.Boosts,
        }
        result, err := s.callAdminAPI(r.Context(), "/v1/channels/prepaid-giveaways/create", req)
        writeCommandResultAPI(w, result, err)
}
