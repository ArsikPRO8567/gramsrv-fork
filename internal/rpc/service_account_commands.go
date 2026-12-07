package rpc

import (
        "context"
        "crypto/rand"
        "encoding/binary"
        "errors"
        "fmt"
        "math/big"
        "strconv"
        "strings"
        "time"

        "github.com/iamxvbaba/td/tg"
        "go.uber.org/zap"

        "telesrv/internal/domain"
)

// Раунд 55: команды служебного аккаунта 777000 (аналог тестового сервера
// Telegram, где 777000 выдаёт премиум/звёзды/TON разработчикам).
//
// Формат (принимается в личных сообщениях к 777000):
//
//      /{premium|stars|ton} {количество} {получатель} {[необязательно] отправитель}
//
//   - premium — месяцы (целое); stars — целое; ton — дробное (пример 1.0005);
//   - получатель — user:100100 | channel:2 | me («me» — самому себе;
//     для premium каналов «me» игнорируется: канальная подписка в модели
//     сервера не существует, команда молча не выполняется);
//   - отправитель — user:111222: от его имени уходит сервисное сообщение,
//     записывается транзакция и отправляются средства (или подписка);
//     по умолчанию отправитель — 777000.
//
// Команда выполняется ТОЛЬКО для аккаунтов с флагом service_account и
// молча: ответ на команду не отправляется ни при успехе, ни при ошибке.
// Получателю-каналу сервисное сообщение не отправляется, но транзакция
// создаётся.

const (
        // serviceCmdMaxPremiumMonths — потолок месяцев подписки командой.
        serviceCmdMaxPremiumMonths = 120
        // premiumCmdFallbackStarsPerMonth (раунд 56) — звёздная цена месяца
        // подписки для заголовка сервисного сообщения, когда план Premium
        // недоступен (минимальный дефолтный план: 3 месяца = 750 звёзд).
        premiumCmdFallbackStarsPerMonth = 250
        // serviceCmdMaxStars — потолок звёзд одной команды (совпадает с админ-выдачей).
        serviceCmdMaxStars = 1_000_000_000
        // serviceCmdMaxTonNanoton — потолок TON одной команды (100 000 TON).
        serviceCmdMaxTonNanoton = 100_000_000_000_000
        // serviceCmdMinTonNanoton — минимальная осмысленная сумма (0.000001 TON).
        serviceCmdMinTonNanoton = 1_000
)

// serviceAccountCommand — разобранная команда 777000.
type serviceAccountCommand struct {
        Kind        string // "premium" | "stars" | "ton"
        Months      int
        Stars       int64
        Nanoton     int64
        Recipient   domain.Peer
        RecipientMe bool
        Sender      domain.Peer // zero = отправитель по умолчанию (777000)
}

// parseServiceAccountPeer разбирает "user:100100" / "channel:2" / "me".
func parseServiceAccountPeer(field string) (domain.Peer, bool, bool) {
        if field == "me" {
                return domain.Peer{}, true, true
        }
        kind, idRaw, ok := strings.Cut(field, ":")
        if !ok {
                return domain.Peer{}, false, false
        }
        id, err := strconv.ParseInt(idRaw, 10, 64)
        if err != nil || id <= 0 || id > 1<<53 {
                return domain.Peer{}, false, false
        }
        switch strings.ToLower(kind) {
        case "user":
                return domain.Peer{Type: domain.PeerTypeUser, ID: id}, false, true
        case "channel":
                return domain.Peer{Type: domain.PeerTypeChannel, ID: id}, false, true
        }
        return domain.Peer{}, false, false
}

// parseServiceAccountTonAmount — дробное количество TON в нанотоны
// (big.Rat: без накопления ошибок float; 1.0005 → 1000500000).
func parseServiceAccountTonAmount(field string) (int64, bool) {
        rat, ok := new(big.Rat).SetString(field)
        if !ok || rat.Sign() <= 0 {
                return 0, false
        }
        nano := new(big.Rat).Mul(rat, big.NewRat(1_000_000_000, 1))
        if !nano.IsInt() {
                return 0, false
        }
        num := nano.Num()
        if !num.IsInt64() {
                return 0, false
        }
        return num.Int64(), true
}

// parseServiceAccountCommand разбирает текст команды; ok=false — это не
// команда 777000 (обычный текст), ошибки количества/пиров тоже дают
// ok=false, чтобы молча не реагировать на мусор.
func parseServiceAccountCommand(text string) (*serviceAccountCommand, bool) {
        fields := strings.Fields(strings.TrimSpace(text))
        if len(fields) < 3 || len(fields) > 4 {
                return nil, false
        }
        if !strings.HasPrefix(fields[0], "/") {
                return nil, false
        }
        cmd := &serviceAccountCommand{Kind: strings.ToLower(strings.TrimPrefix(fields[0], "/"))}
        switch cmd.Kind {
        case "premium":
                months, err := strconv.Atoi(fields[1])
                if err != nil || months < 1 || months > serviceCmdMaxPremiumMonths {
                        return nil, false
                }
                cmd.Months = months
        case "stars":
                stars, err := strconv.ParseInt(fields[1], 10, 64)
                if err != nil || stars < 1 || stars > serviceCmdMaxStars {
                        return nil, false
                }
                cmd.Stars = stars
        case "ton":
                nano, ok := parseServiceAccountTonAmount(fields[1])
                if !ok || nano < serviceCmdMinTonNanoton || nano > serviceCmdMaxTonNanoton {
                        return nil, false
                }
                cmd.Nanoton = nano
        default:
                return nil, false
        }
        recipient, me, ok := parseServiceAccountPeer(fields[2])
        if !ok {
                return nil, false
        }
        cmd.Recipient, cmd.RecipientMe = recipient, me
        if len(fields) == 4 {
                sender, senderMe, ok := parseServiceAccountPeer(fields[3])
                if !ok || senderMe || sender.Type != domain.PeerTypeUser {
                        return nil, false
                }
                cmd.Sender = sender
        }
        return cmd, true
}

// serviceCommandRandomID — разовый nonzero random_id сервисного сообщения.
func serviceCommandRandomID() int64 {
        var buf [8]byte
        if _, err := rand.Read(buf[:]); err != nil {
                // Криптографический источник не отказывает в Linux; fallback по
                // времени — формальная ветка на невозможный сценарий.
                id := time.Now().UnixNano() & 0x7fffffffffffffff
                if id == 0 {
                        return 1
                }
                return id
        }
        id := int64(binary.LittleEndian.Uint64(buf[:]) & 0x7fffffffffffffff)
        if id == 0 {
                return 1
        }
        return id
}

// execServiceAccountCommand — точка входа команды из sendOutgoing: разбирает
// текст, проверяет флаг service_account у отправителя и молча исполняет.
// Ошибки не возвращаются наружу (ответ клиенту не отправляется по спецификации),
// только логируются.
func (r *Router) execServiceAccountCommand(ctx context.Context, actorUserID int64, text string) {
        cmd, ok := parseServiceAccountCommand(text)
        if !ok {
                return
        }
        if !r.actorIsServiceAccount(ctx, r.deps.GiftActorRules, actorUserID) {
                return
        }
        recipient := cmd.Recipient
        if cmd.RecipientMe {
                recipient = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
        }
        senderID := domain.OfficialSystemUserID
        if cmd.Sender.ID > 0 {
                senderID = cmd.Sender.ID
        }
        var err error
        switch cmd.Kind {
        case "premium":
                err = r.execServiceAccountPremium(ctx, actorUserID, senderID, recipient, cmd.Months)
        case "stars":
                err = r.execServiceAccountStars(ctx, senderID, recipient, cmd.Stars)
        case "ton":
                err = r.execServiceAccountTon(ctx, senderID, recipient, cmd.Nanoton)
        }
        if err != nil {
                r.log.Warn("777000 service command failed",
                        append(r.contextLogFields(ctx),
                                zap.Int64("actor_user_id", actorUserID),
                                zap.Int64("sender_user_id", senderID),
                                zap.String("recipient_type", string(recipient.Type)),
                                zap.Int64("recipient_id", recipient.ID),
                                zap.String("kind", cmd.Kind),
                                zap.Error(err))...)
        }
}

// execServiceAccountPremium — выдача подписки: получатель — только
// пользователь (канальный premium в модели сервера не существует — команда
// молча игнорируется). Подписка выдаётся premium-сервисом, сервисное
// сообщение messageActionGiftPremium уходит от имени отправителя.
func (r *Router) execServiceAccountPremium(ctx context.Context, actorUserID, senderID int64, recipient domain.Peer, months int) error {
        if recipient.Type != domain.PeerTypeUser || recipient.ID <= 0 {
                return fmt.Errorf("premium recipient must be a user")
        }
        if r.deps.Premium == nil {
                return fmt.Errorf("premium dependency is not configured")
        }
        now := int(r.clock.Now().Unix())
        plan, planErr := r.deps.Premium.Plan(ctx, months)
        durationDays := months * 30
        // Раунд 56: цена месяца подписки для заголовка сообщения — план
        // каталога, fallback 250 звёзд/месяц (минимальный дефолтный план).
        priceStars := int64(premiumCmdFallbackStarsPerMonth) * int64(months)
        if planErr == nil {
                if plan.DurationDays > 0 {
                        durationDays = plan.DurationDays
                }
                if plan.AmountStars > 0 {
                        priceStars = plan.AmountStars
                }
        } else if !errors.Is(planErr, domain.ErrPremiumPlanUnavailable) {
                return planErr
        }
        if _, _, err := r.deps.Premium.Grant(ctx, domain.PremiumAdminGrantRequest{
                UserID:       recipient.ID,
                ActorUserID:  actorUserID,
                Months:       months,
                DurationDays: durationDays,
                Date:         now,
                Reason:       "777000 service command",
                CommandKey:   fmt.Sprintf("777000cmd:%d:%d:%d:%d", actorUserID, recipient.ID, months, now),
        }); err != nil {
                return err
        }
        if r.deps.Messages == nil {
                return nil
        }
        // Раунд 56: цена подписки — crypto-пара TON «n TON (~ n $)»
        // (звёздная цена плана × GiftStarsNanotonPerStar); клиент собирает
        // заголовок из ActionGiftInbound с un1 = отправитель и рисует блок
        // премиум-подарка по числу месяцев.
        nanoton := domain.PremiumGiftTonNanoton(priceStars)
        _, err := r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                SenderUserID:    senderID,
                RecipientUserID: recipient.ID,
                RandomID:        serviceCommandRandomID(),
                Date:            now,
                Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                        ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftPremium,
                                GiftPremium: &domain.MessageGiftPremiumAction{
                                        Currency: "USD", Amount: domain.GiftTonUsdCents(nanoton),
                                        Days:     durationDays,
                                        CryptoCurrency: "TON", CryptoAmount: nanoton,
                                }}},
        })
        return err
}

// execServiceAccountBalance — выдача звёзд (stars>0) или TON (nanoton>0).
// Пользователь-получатель получает ещё и сервисное сообщение
// messageActionGiftStars от имени отправителя с ценами продуктивного сервера
// и transaction_id кредитной строки; получателю-каналу сообщение не
// отправляется, но транзакция канального леджера создаётся. Раунд 56:
// средства отправителя не списываются НИКОГДА — балансы команды выпускаются
// сервером (mint), отправитель лишь задаёт отправителя транзакции и
// сервисного сообщения.

func (r *Router) execServiceAccountTon(ctx context.Context, senderID int64, recipient domain.Peer, nanoton int64) error {
        if r.deps.Gifts == nil {
                return fmt.Errorf("gifts dependency is not configured")
        }
        now := int(r.clock.Now().Unix())
        peer := domain.Peer{Type: domain.PeerTypeUser, ID: senderID}
        // Раунд 56: баланс отправителя не затрагивается — средства выпускаются
        // сервером (mint), отправитель задаёт только отправителя проводки.
        if recipient.Type == domain.PeerTypeChannel {
                // Каналу сервисное сообщение не отправляется — только транзакция.
                _, _, err := r.deps.Gifts.AdminCreditChannelTon(ctx, recipient.ID, nanoton, domain.StarsReasonAdjust, peer, now, "", "")
                return err
        }
        if recipient.Type != domain.PeerTypeUser {
                return fmt.Errorf("ton recipient must be a user or channel")
        }
        // Раунд 59: transaction_id возвращён в сервисное сообщение — эталон
        // (скриншот с прода кода Дурова) показывает поле «Транзакция» именно у
        // получателя; flags.0 messageActionGiftTon проектируется только в
        // вью получателя (convert_messages.go: !msg.Out), у отправителя поля
        // по-прежнему нет.
        balanceAfter, transactionID, err := r.deps.Gifts.AdminCreditTon(ctx, recipient.ID, nanoton, domain.StarsReasonAdjust, peer, now, "", "")
        if err != nil {
                return err
        }
        if r.deps.Messages != nil {
                // Раунд 58: формат продуктивного сервера: messageActionGiftTon с
                // USD-эквивалентом в центах и crypto-парой TON в нанотонах.
                // Раунд 59: поле транзакции восстановлено для получателя.
                if _, serr := r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                        SenderUserID:    senderID,
                        RecipientUserID: recipient.ID,
                        RandomID:        serviceCommandRandomID(),
                        Date:            now,
                        Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftTon,
                                        GiftTon: &domain.MessageGiftTonAction{
                                                Currency: "USD", Amount: domain.GiftTonUsdCents(nanoton),
                                                CryptoCurrency: "TON", CryptoAmount: nanoton,
                                                TransactionID: transactionID,
                                                BalanceAfter: balanceAfter,
                                        }}},
                }); serr != nil {
                        return serr
                }
        }
        // Вне-PTS обновление баланса TON получателя.
        r.pushUserUpdates(ctx, recipient.ID, &tg.Updates{
                Updates: []tg.UpdateClass{&tg.UpdateStarsBalance{Balance: &tg.StarsTonAmount{Amount: balanceAfter}}},
                Date:    now,
        })
        return nil
}

func (r *Router) execServiceAccountStars(ctx context.Context, senderID int64, recipient domain.Peer, stars int64) error {
        if r.deps.Stars == nil {
                return fmt.Errorf("stars dependency is not configured")
        }
        if r.deps.Gifts == nil {
                return fmt.Errorf("gifts dependency is not configured")
        }
        now := int(r.clock.Now().Unix())
        peer := domain.Peer{Type: domain.PeerTypeUser, ID: senderID}
        transactionID := domain.NewStarsTransactionID(false)
        // Раунд 56: баланс отправителя не затрагивается — средства выпускаются
        // сервером (mint), публичный id транзакции идёт в кредитную строку
        // получателя; отправитель задаёт только отправителя проводки.
        if recipient.Type == domain.PeerTypeChannel {
                _, _, err := r.deps.Gifts.AdminCreditChannelStars(ctx, recipient.ID, stars, domain.StarsReasonAdjust, peer, now, "", "")
                return err
        }
        if recipient.Type != domain.PeerTypeUser {
                return fmt.Errorf("stars recipient must be a user or channel")
        }
        balance, err := r.deps.Stars.CreditFlags(ctx, recipient.ID, stars, domain.StarsReasonAdjust, peer,
                domain.StarsLedgerFlags{TransactionID: transactionID})
        if err != nil {
                return err
        }
        balanceAfter := balance.Balance
        if r.deps.Messages != nil {
                crypto := domain.GiftStarsCryptoAmount(stars)
                if _, serr := r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                        SenderUserID:    senderID,
                        RecipientUserID: recipient.ID,
                        RandomID:        serviceCommandRandomID(),
                        Date:            now,
                        Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftStars,
                                        GiftStars: &domain.MessageGiftStarsAction{
                                                Currency: "USD", Amount: domain.GiftTonUsdCents(crypto),
                                                Stars: stars, CryptoCurrency: "TON", CryptoAmount: crypto,
                                                TransactionID: transactionID, BalanceAfter: balanceAfter,
                                        }}},
                }); serr != nil {
                        return serr
                }
        }
        r.pushUserUpdates(ctx, recipient.ID, &tg.Updates{
                Updates: []tg.UpdateClass{&tg.UpdateStarsBalance{Balance: &tg.StarsAmount{Amount: balanceAfter}}},
                Date:    now,
        })
        return nil
}
