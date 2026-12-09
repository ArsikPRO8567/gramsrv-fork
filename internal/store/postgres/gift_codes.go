package postgres

import (
        "context"
        "crypto/rand"
        "encoding/hex"
        "errors"
        "fmt"

        "github.com/jackc/pgx/v5"

        "telesrv/internal/domain"
        "telesrv/internal/store/postgres/sqlcgen"
)

// GiftCodesStore реализует выпуск, проверку и активацию гифткодов Premium.
// Активация продлевает users.premium_expires_at — той же семантикой, что и
// покупки Premium (максимальная из текущей и новой даты).
type GiftCodesStore struct {
        db    sqlcgen.DBTX
        users *UserStore
}

// NewGiftCodesStore создаёт store гифткодов на пуле/транзакции.
func NewGiftCodesStore(db sqlcgen.DBTX) *GiftCodesStore {
        return &GiftCodesStore{db: db, users: NewUserStore(db)}
}

// NewGiftCodeSlug генерирует случайный slug гифткода (32 hex-символа).
func NewGiftCodeSlug() string {
        buf := make([]byte, 16)
        if _, err := rand.Read(buf); err != nil {
                panic(fmt.Sprintf("generate gift code slug: %v", err))
        }
        return hex.EncodeToString(buf)
}

const giftCodeColumns = `slug, creator_user_id, channel_id, giveaway_message_id, months, days,
via_giveaway, unclaimed, source, status, COALESCE(used_by_user_id, 0), COALESCE(EXTRACT(epoch FROM used_at)::bigint, 0),
EXTRACT(epoch FROM created_at)::bigint`

func scanGiftCode(row pgx.Row) (domain.GiftCode, error) {
        var g domain.GiftCode
        err := row.Scan(&g.Slug, &g.CreatorUserID, &g.ChannelID, &g.GiveawayMsgID, &g.Months, &g.Days,
                &g.ViaGiveaway, &g.Unclaimed, &g.Source, &g.Status, &g.UsedByUserID, &g.UsedAt, &g.CreatedAt)
        if err != nil {
                return domain.GiftCode{}, err
        }
        return g, nil
}

// CreateGiftCode выпускает код. Повторный вызов с тем же slug возвращает
// существующий код без ошибки (идемпотентный выпуск в транзакции розыгрыша).
// Раунд 62: code.CreatedAt > 0 задаёт дату создания кода явно — дата начала
// розыгрыша для призовых кодов (в параметрах гифткода присутствует дата
// начала розыгрыша).
func (s *GiftCodesStore) CreateGiftCode(ctx context.Context, code domain.GiftCode) (domain.GiftCode, error) {
        if code.Slug == "" || len(code.Slug) > domain.MaxGiftCodeSlugLen || code.Months <= 0 || code.Days <= 0 {
                return domain.GiftCode{}, domain.ErrGiftCodeInvalid
        }
        if code.Status == "" {
                code.Status = domain.GiftCodeStatusActive
        }
        if code.Source == "" {
                code.Source = domain.GiftCodeSourceGiveaway
        }
        createdAtExpr := `now()`
        args := []any{code.Slug, code.CreatorUserID, code.ChannelID, code.GiveawayMsgID, code.Months, code.Days,
                code.ViaGiveaway, code.Unclaimed, code.Source, code.Status}
        if code.CreatedAt > 0 {
                createdAtExpr = `to_timestamp($11)`
                args = append(args, code.CreatedAt)
        }
        err := s.db.QueryRow(ctx, `INSERT INTO gift_codes
(slug, creator_user_id, channel_id, giveaway_message_id, months, days, via_giveaway, unclaimed, source, status, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,`+createdAtExpr+`)
ON CONFLICT (slug) DO UPDATE SET slug=EXCLUDED.slug
RETURNING `+giftCodeColumns,
                args...).
                Scan(&code.Slug, &code.CreatorUserID, &code.ChannelID, &code.GiveawayMsgID, &code.Months, &code.Days,
                        &code.ViaGiveaway, &code.Unclaimed, &code.Source, &code.Status, &code.UsedByUserID, &code.UsedAt, &code.CreatedAt)
        if err != nil {
                return domain.GiftCode{}, fmt.Errorf("create gift code: %w", err)
        }
        return code, nil
}

// GiftCode читает код по slug.
func (s *GiftCodesStore) GiftCode(ctx context.Context, slug string) (domain.GiftCode, bool, error) {
        code, err := scanGiftCode(s.db.QueryRow(ctx, `SELECT `+giftCodeColumns+` FROM gift_codes WHERE slug=$1`, slug))
        if err != nil {
                if errors.Is(err, pgx.ErrNoRows) {
                        return domain.GiftCode{}, false, nil
                }
                return domain.GiftCode{}, false, fmt.Errorf("get gift code: %w", err)
        }
        return code, true, nil
}

// UseGiftCode атомарно активирует код: только active-код, только целевой
// пользователь (пользователь или служебный бот), продлевает premium_expires_at.
func (s *GiftCodesStore) UseGiftCode(ctx context.Context, slug string, userID int64, now int) (domain.GiftCode, domain.User, error) {
        var code domain.GiftCode
        var user domain.User
        err := withTx(ctx, s.db, "use gift code", func(tx pgx.Tx) error {
                loaded, loadErr := scanGiftCode(tx.QueryRow(ctx, `SELECT `+giftCodeColumns+`
FROM gift_codes WHERE slug=$1 FOR UPDATE`, slug))
                if loadErr != nil {
                        if errors.Is(loadErr, pgx.ErrNoRows) {
                                return domain.ErrGiftCodeInvalid
                        }
                        return loadErr
                }
                if loaded.Status != domain.GiftCodeStatusActive {
                        return domain.ErrGiftCodeUsed
                }
                var premiumUntil int
                if err := tx.QueryRow(ctx, `SELECT COALESCE(premium_expires_at, 0) FROM users WHERE id=$1 FOR UPDATE`, userID).
                        Scan(&premiumUntil); err != nil {
                        if errors.Is(err, pgx.ErrNoRows) {
                                return domain.ErrGiftCodeInvalid
                        }
                        return err
                }
                // Активация: продлеваем от max(now, текущий premium) — как покупки Premium.
                startsAt := now
                if premiumUntil > startsAt {
                        startsAt = premiumUntil
                }
                until := startsAt + loaded.Days
                if _, err := tx.Exec(ctx, `UPDATE users SET premium_expires_at=to_timestamp($2),
premium_updated_at=to_timestamp($2), updated_at=now()
WHERE id=$1`, userID, until); err != nil {
                        return err
                }
                if _, err := tx.Exec(ctx, `UPDATE gift_codes SET status='used', used_by_user_id=$2, used_at=to_timestamp($3)
WHERE slug=$1`, slug, userID, now); err != nil {
                        return err
                }
                // Свежая проекция пользователя внутри транзакции (как в settlePremiumPayment).
                fresh, found, err := NewUserStore(tx).ByID(ctx, userID)
                if err != nil {
                        return err
                }
                if !found {
                        return domain.ErrGiftCodeInvalid
                }
                user = fresh
                loaded.Status = domain.GiftCodeStatusUsed
                loaded.UsedByUserID = userID
                loaded.UsedAt = now
                code = loaded
                return nil
        })
        if err != nil {
                return domain.GiftCode{}, domain.User{}, err
        }
        return code, user, nil
}

// ListGiftCodes — последние коды (админ-диагностика).
func (s *GiftCodesStore) ListGiftCodes(ctx context.Context, limit int) ([]domain.GiftCode, error) {
        if limit <= 0 || limit > 200 {
                limit = 50
        }
        rows, err := s.db.Query(ctx, `SELECT `+giftCodeColumns+` FROM gift_codes
ORDER BY created_at DESC, slug LIMIT $1`, limit)
        if err != nil {
                return nil, fmt.Errorf("list gift codes: %w", err)
        }
        defer rows.Close()
        out := make([]domain.GiftCode, 0, limit)
        for rows.Next() {
                code, scanErr := scanGiftCode(rows)
                if scanErr != nil {
                        return nil, scanErr
                }
                out = append(out, code)
        }
        return out, rows.Err()
}
