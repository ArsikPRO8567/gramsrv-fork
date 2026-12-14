package rpc

import (
        "context"
        "testing"
        "time"

        "github.com/iamxvbaba/td/clock"
        "github.com/iamxvbaba/td/tg"
        "go.uber.org/zap"

        "telesrv/internal/domain"
)

// Раунд 69: регрессионные тесты значка заморозки. До фикса запись значка в
// nil-карту botVerificationMap паниковала («assignment to entry in nil map»)
// и роняла users.getFullUser — сценарий: у пира нет ни одной реальной метки
// верификации, заморозка активна с show_badge=true. Читатели профиля
// замороженного аккаунта обычно видят именно это: пустая карта меток плюс
// заморозочный значок.

func freezeBadgeTestRouter(t *testing.T) *Router {
        t.Helper()
        freeze := domain.AccountFreeze{
                UserID:    1001,
                Frozen:    true,
                ShowBadge: true,
                Since:     time.Unix(1_700_000_000, 0).UTC(),
        }
        return New(Config{FreezeBadgeDocumentID: 5431895003821513760}, Deps{
                AccountFreeze:    &frozenGateFreezeProvider{freeze: freeze, found: true},
                BotVerifications: newFakeBotVerifications(),
        }, zap.NewNop(), clock.System)
}

func TestApplyBotVerificationIconsFrozenBadgeWithEmptyVerifications(t *testing.T) {
        // Пустая карта меток верификации (botVerificationMap -> nil) больше не
        // роняет проекцию: значок заморозки замещает «ничего» и кодируется как
        // раньше — до фикса эта последовательность паниковала на границе ответа
        // users.getFullUser.
        r := freezeBadgeTestRouter(t)
        users := []tg.UserClass{tgUser(domain.User{ID: 1001})}

        r.applyBotVerificationIconsToPeerObjects(context.Background(), users, nil)

        u := users[0].(*tg.User)
        icon, ok := u.GetBotVerificationIcon()
        if !ok || icon != r.cfg.FreezeBadgeDocumentID {
                t.Fatalf("bot_verification_icon = %d ok=%v, want %d", icon, ok, r.cfg.FreezeBadgeDocumentID)
        }
}

func TestFreezeBadgeCarriesFrozenSignatureInUserFull(t *testing.T) {
        // Раунд 69: подпись «This account is frozen.» добавляется к метке
        // заморозки автоматически — официальный клиент рисует её рядом со
        // значком (botVerification.description в userFull).
        r := freezeBadgeTestRouter(t)
        full := &tg.UserFull{}

        r.applyBotVerificationToUserFull(context.Background(), 1001, full)

        mark, ok := full.GetBotVerification()
        if !ok {
                t.Fatal("userFull.bot_verification not set")
        }
        if mark.BotID != domain.OfficialSystemUserID {
                t.Fatalf("bot_id = %d, want %d", mark.BotID, domain.OfficialSystemUserID)
        }
        if mark.Icon != r.cfg.FreezeBadgeDocumentID {
                t.Fatalf("icon = %d, want %d", mark.Icon, r.cfg.FreezeBadgeDocumentID)
        }
        if mark.Description.Text != FreezeBadgeDescription {
                t.Fatalf("description = %q, want %q", mark.Description.Text, FreezeBadgeDescription)
        }
}

func TestFreezeBadgeSignatureHiddenWithoutShowBadge(t *testing.T) {
        // show_badge=false скрывает и значок, и подпись целиком: метка не
        // кодируется вовсе, а не отдаётся с пустым описанием.
        freeze := domain.AccountFreeze{UserID: 1001, Frozen: true}
        r := New(Config{FreezeBadgeDocumentID: 5431895003821513760}, Deps{
                AccountFreeze:    &frozenGateFreezeProvider{freeze: freeze, found: true},
                BotVerifications: newFakeBotVerifications(),
        }, zap.NewNop(), clock.System)
        full := &tg.UserFull{}

        r.applyBotVerificationToUserFull(context.Background(), 1001, full)

        if _, ok := full.GetBotVerification(); ok {
                t.Fatal("userFull.bot_verification set, want absent for show_badge=false")
        }
}

func TestFreezeBadgeSignatureSurvivesRealMarkReplacement(t *testing.T) {
        // Заморозка замещает реальную метку от другого верификатора (раунд 68),
        // и подпись заморозки при этом сохраняется — описание идёт от
        // заморозочной метки, а не от замещённой.
        r := freezeBadgeTestRouter(t)
        verifier := r.deps.BotVerifications.(*fakeBotVerifications)
        verifier.settings[555] = domain.BotVerifierSettings{
                BotID:          555,
                Enabled:        true,
                IconDocumentID: 42,
                CompanyName:    "Real Verifier",
        }
        verifier.marks[domain.Peer{Type: domain.PeerTypeUser, ID: 1001}] = domain.CustomVerification{
                VerifierBotID:  555,
                Peer:           domain.Peer{Type: domain.PeerTypeUser, ID: 1001},
                IconDocumentID: 42,
                Description:    "Was verified by organization \"Real Verifier\"",
        }
        full := &tg.UserFull{}

        r.applyBotVerificationToUserFull(context.Background(), 1001, full)

        mark, ok := full.GetBotVerification()
        if !ok {
                t.Fatal("userFull.bot_verification not set")
        }
        if mark.BotID != domain.OfficialSystemUserID {
                t.Fatalf("bot_id = %d, want the freeze verifier %d", mark.BotID, domain.OfficialSystemUserID)
        }
        if mark.Description.Text != FreezeBadgeDescription {
                t.Fatalf("description = %q, want %q", mark.Description.Text, FreezeBadgeDescription)
        }
}
