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

// Раунды 55/56/59/61/62: команды служебного аккаунта 777000 (аналог тестового
// сервера Telegram, где 777000 выдаёт премиум/звёзды/TON разработчикам).
//
// Формат (принимается в личных сообщениях к 777000):
//
//      /{premium|stars|ton} {количество} {получатель} {[необяз.] отправитель} {[premium] is_giftcode:value} {[premium] as_prize:value}
//
//   - ОБЯЗАТЕЛЬНЫ только 2 аргумента — количество и получатель (раунд 62);
//     остальные параметры опциональны и могут идти в любом порядке после
//     получателя;
//   - premium — месяцы (целое); stars — целое; ton — дробное (пример 1.0005);
//   - получатель и отправитель — user:100100 | channel:2 | me | 100100 |
//     @username; «me» в получателе — самому автору команды, «me» в поле
//     отправителя — выдача от имени самого автора (раунд 62; для premium
//     канальные получатели не поддерживаются: канальная подписка в модели
//     сервера не существует — команда молча не выполняется);
//   - отправитель по умолчанию — 777000;
//   - is_giftcode (только premium) — true|false: при true получателю вместо
//     подписки уходит гифткод (messageActionGiftCode с slug, активация
//     payments.applyGiftCode);
//   - as_prize (только premium, раунд 62) — true|false: сообщение
//     messageActionGiftCode с гифткодом и полной ценой приза
//     (currency/amount/crypto_currency/crypto_amount); указанный as_prize
//     игнорирует is_giftcode — сообщение принудительно содержит гифткод.
//     Формат указания флагов: is_giftcode:false, as_prize:true.
//
// Команда выполняется только для аккаунтов с флагом service_account (раунд
// 62: флаг support права на команды больше не даёт). Ответ на команду не
// отправляется ни при успехе, ни при ошибке — исполнение тихое, ошибки только
// в лог. Получателю-каналу сервисное сообщение не отправляется, но транзакция
// создаётся. Стикер подарка нормализуется по диапазону месяцев
// (domain.PremiumGiftStickerDays: 1-5 зелёный / 6-11 синий / 12+ красный).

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

// serviceAccountRef — получатель/отправитель команды: peer, «me» или имя
// пользователя (разрешается на этапе исполнения через Users.ResolveUsername).
type serviceAccountRef struct {
        Peer     domain.Peer
        Me       bool
        Username string // без «@»; пусто, если ref задан peer'ом или «me»
}

// serviceAccountCommand — разобранная команда 777000.
type serviceAccountCommand struct {
        Kind       string // "premium" | "stars" | "ton"
        Months     int
        Stars      int64
        Nanoton    int64
        Recipient  serviceAccountRef
        Sender     serviceAccountRef // zero = отправитель по умолчанию (777000)
        IsGiftcode bool              // только premium (раунд 60/61)
        AsPrize    bool              // только premium (раунд 62): гифткод с полной ценой приза
}

// parseServiceAccountRef разбирает "user:100100" / "channel:2" / "me" /
// "100100" (голый числовой id) / "@username" / "username". Голый id —
// пользователь; канальный sender по-прежнему запрещён на этапе разбора.
func parseServiceAccountRef(field string, allowChannel bool) (serviceAccountRef, bool) {
        field = strings.TrimSpace(field)
        if field == "" {
                return serviceAccountRef{}, false
        }
        if field == "me" {
                return serviceAccountRef{Me: true}, true
        }
        if id, err := strconv.ParseInt(field, 10, 64); err == nil {
                if id <= 0 || id > 1<<53 {
                        return serviceAccountRef{}, false
                }
                return serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: id}}, true
        }
        if strings.HasPrefix(field, "@") {
                name := strings.TrimPrefix(field, "@")
                if name == "" || len(name) > 64 {
                        return serviceAccountRef{}, false
                }
                return serviceAccountRef{Username: name}, true
        }
        kind, idRaw, ok := strings.Cut(field, ":")
        if ok {
                id, err := strconv.ParseInt(idRaw, 10, 64)
                if err != nil || id <= 0 || id > 1<<53 {
                        return serviceAccountRef{}, false
                }
                switch strings.ToLower(kind) {
                case "user":
                        return serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: id}}, true
                case "channel":
                        if !allowChannel {
                                return serviceAccountRef{}, false
                        }
                        return serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: id}}, true
                }
                return serviceAccountRef{}, false
        }
        // Голое слово — имя пользователя без «@» (синтаксис раунда 60).
        if len(field) > 64 || strings.ContainsAny(field, " \t:") {
                return serviceAccountRef{}, false
        }
        return serviceAccountRef{Username: field}, true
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

// parseServiceAccountFlag распознаёт необязательный хвостовой true/false.
func parseServiceAccountFlag(field string) (value, isFlag bool) {
        switch strings.ToLower(strings.TrimSpace(field)) {
        case "true":
                return true, true
        case "false":
                return false, true
        }
        return false, false
}

// parseServiceAccountNamedFlag разбирает флаг формата «имя:значение» (раунд
// 62: is_giftcode:false, as_prize:true). Возвращает имя, значение и признак,
// что поле вообще является named-флагом.
func parseServiceAccountNamedFlag(field string) (name string, value, isFlag bool) {
        name, raw, ok := strings.Cut(field, ":")
        if !ok || name == "" || raw == "" {
                return "", false, false
        }
        switch strings.ToLower(strings.TrimSpace(name)) {
        case "is_giftcode", "as_prize":
        default:
                return "", false, false
        }
        value, ok = parseServiceAccountFlag(raw)
        if !ok {
                return "", false, false
        }
        return strings.ToLower(name), value, true
}

// parseServiceAccountCommand разбирает текст команды; ok=false — это не
// команда 777000 (обычный текст), ошибки количества/пиров тоже дают
// ok=false, чтобы молча не реагировать на мусор.
//
// Аргументы (раунд 62): {количество} {получатель} [отправитель|флаг...].
// Обязательны только первые два. Далее в любом порядке: отправитель
// (user:…/@username/число/me) и named-флаги is_giftcode:value / as_prize:value
// (только premium; bare true/false остаётся допустимым как is_giftcode —
// совместимость с синтаксисом раунда 60).
func parseServiceAccountCommand(text string) (*serviceAccountCommand, bool) {
        fields := strings.Fields(strings.TrimSpace(text))
        // Раунд 62: максимум 6 полей — команда + количество + получатель +
        // отправитель + два named-флага (is_giftcode, as_prize).
        if len(fields) < 3 || len(fields) > 6 {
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
        recipient, ok := parseServiceAccountRef(fields[2], true)
        if !ok {
                return nil, false
        }
        cmd.Recipient = recipient
        senderSet := false
        bareFlagSet := false
        for i := 3; i < len(fields); i++ {
                // Named-флаг формата «имя:значение» (раунд 62) — только для premium.
                if name, value, isNamed := parseServiceAccountNamedFlag(fields[i]); isNamed {
                        if cmd.Kind != "premium" {
                                return nil, false
                        }
                        if name == "is_giftcode" {
                                cmd.IsGiftcode = value
                        } else {
                                cmd.AsPrize = value
                        }
                        continue
                }
                // Bare true/false — legacy-флаг is_giftcode раунда 60 (премиум);
                // допустим и после явного отправителя (полный синтаксис раунда 60:
                // «/premium 9 @alice @bob true»). Второй bare-флаг — мусор.
                if value, isFlag := parseServiceAccountFlag(fields[i]); isFlag {
                        if cmd.Kind != "premium" || bareFlagSet {
                                return nil, false
                        }
                        bareFlagSet = true
                        cmd.IsGiftcode = value
                        continue
                }
                if senderSet {
                        return nil, false // отправитель уже задан — лишнее поле
                }
                // Раунд 64: канал в поле отправителя допустим (channel:2) —
                // для гифткода пира уходит в данные (checkedGiftCode.from_id).
                sender, ok := parseServiceAccountRef(fields[i], true)
                if !ok {
                        return nil, false // «me» в поле отправителя допустим (раунд 62)
                }
                cmd.Sender = sender
                senderSet = true
        }
        if cmd.AsPrize {
                // as_prize принудительно содержит гифткод — is_giftcode игнорируется.
                cmd.IsGiftcode = true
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

// issuerMayRunServiceCommand — флаг service_account у автора команды
// (раунд 62: флаг support права на команды 777000 больше не даёт — команды
// выполняются только для аккаунтов, помеченных service_account).
func (r *Router) issuerMayRunServiceCommand(ctx context.Context, actorUserID int64) bool {
        if actorUserID <= 0 {
                return false
        }
        // Раунд 62: только service_account; support-аккаунты больше не проходят.
        return r.actorIsServiceAccount(ctx, r.deps.GiftActorRules, actorUserID)
}

// execServiceAccountCommand — точка входа команды из sendOutgoing: разбирает
// текст, проверяет флаг service_account/support у отправителя и молча
// исполняет. Ошибки не возвращаются наружу (ответ клиенту не отправляется по
// спецификации), только логируются. randomID — идемпотентность выдачи
// подписки/гифткода при повторной отправке того же сообщения.
func (r *Router) execServiceAccountCommand(ctx context.Context, actorUserID, randomID int64, text string) {
        cmd, ok := parseServiceAccountCommand(text)
        if !ok {
                return
        }
        if !r.issuerMayRunServiceCommand(ctx, actorUserID) {
                return
        }
        recipientRef, err := r.resolveServiceAccountRef(ctx, actorUserID, cmd.Recipient)
        if err != nil {
                r.logServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, err)
                return
        }
        senderID := domain.OfficialSystemUserID
        // Раунд 64: пира отправителя для данных гифткода — по умолчанию 777000.
        senderPeer := domain.Peer{Type: domain.PeerTypeUser, ID: domain.OfficialSystemUserID}
        if cmd.Sender.Me {
                // Раунд 62: «me» в поле отправителя — выдача от имени автора команды.
                senderID = actorUserID
                senderPeer = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
        } else if cmd.Sender.Peer.ID > 0 || cmd.Sender.Username != "" {
                senderRef, serr := r.resolveServiceAccountRef(ctx, actorUserID, cmd.Sender)
                if serr != nil || senderRef.Peer.ID <= 0 {
                        r.logServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, fmt.Errorf("invalid sender ref: %w", serr))
                        return
                }
                if senderRef.Peer.Type == domain.PeerTypeChannel {
                        // Раунд 64: канал в поле отправителя допустим для гифткодов
                        // (is_giftcode/as_prize) — пира уходит в данные гифткода
                        // (checkedGiftCode.from_id, «От»); приватное сервисное сообщение
                        // в диалоге получателя всё равно уходит от 777000.
                        senderPeer = senderRef.Peer
                } else if senderRef.Peer.Type == domain.PeerTypeUser {
                        senderID = senderRef.Peer.ID
                        senderPeer = senderRef.Peer
                } else {
                        r.logServiceCommandFailure(ctx, actorUserID, 0, cmd.Kind, fmt.Errorf("invalid sender ref type %q", senderRef.Peer.Type))
                        return
                }
        }
        recipient := recipientRef.Peer
        if recipientRef.Me {
                recipient = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
        }
        var execErr error
        switch cmd.Kind {
        case "premium":
                // Раунд 64: получатель — пользователь; канал допустим только для
                // гифткода (is_giftcode/as_prize) — пира уходит в данные гифткода
                // («Кому»), приватное сообщение каналу не отправляется.
                if recipient.Type == domain.PeerTypeChannel && !cmd.IsGiftcode {
                        execErr = fmt.Errorf("premium recipient must be a user")
                        break
                }
                // Раунд 64: канал-отправитель допустим только для гифткода
                // (прямая выдача/сообщение от канала в личном диалоге невозможны).
                if !cmd.IsGiftcode && senderPeer.Type == domain.PeerTypeChannel {
                        execErr = fmt.Errorf("channel sender is only valid with is_giftcode/as_prize")
                        break
                }
                execErr = r.execServiceAccountPremium(ctx, actorUserID, senderID, recipient, cmd.Months, cmd.IsGiftcode, cmd.AsPrize, randomID, senderPeer)
        case "stars":
                execErr = r.execServiceAccountStars(ctx, senderID, recipient, cmd.Stars)
        case "ton":
                execErr = r.execServiceAccountTon(ctx, senderID, recipient, cmd.Nanoton)
        }
        if execErr != nil {
                r.logServiceCommandFailure(ctx, actorUserID, senderID, cmd.Kind, execErr)
        }
}

// logServiceCommandFailure — единый тихий лог отказа команды 777000.
func (r *Router) logServiceCommandFailure(ctx context.Context, actorUserID, senderID int64, kind string, err error) {
        r.log.Warn("777000 service command failed",
                append(r.contextLogFields(ctx),
                        zap.Int64("actor_user_id", actorUserID),
                        zap.Int64("sender_user_id", senderID),
                        zap.String("kind", kind),
                        zap.Error(err))...)
}

// resolveServiceAccountRef — превращает ref команды в конкретного получателя:
// «me» → автор, имя пользователя → Users.ResolveUsername, peer → как есть.
func (r *Router) resolveServiceAccountRef(ctx context.Context, actorUserID int64, ref serviceAccountRef) (serviceAccountRef, error) {
        if ref.Me || (ref.Peer.ID > 0 && ref.Username == "") {
                return ref, nil
        }
        if ref.Username == "" {
                return serviceAccountRef{}, fmt.Errorf("empty recipient reference")
        }
        if r.deps.Users == nil {
                return serviceAccountRef{}, fmt.Errorf("users dependency is not configured")
        }
        identity, ok := r.deps.Users.(userIdentityResolver)
        if !ok {
                return serviceAccountRef{}, fmt.Errorf("username lookup is unavailable")
        }
        user, found, err := identity.ResolveUsername(ctx, actorUserID, ref.Username)
        if err != nil {
                return serviceAccountRef{}, err
        }
        if !found {
                return serviceAccountRef{}, fmt.Errorf("username @%s not found", ref.Username)
        }
        return serviceAccountRef{Peer: domain.Peer{Type: domain.PeerTypeUser, ID: user.ID}}, nil
}

// userIdentityResolver объявлен в messages_premium_command.go (один общий
// интерфейс на пакет internal/rpc — повторное объявление здесь ломало билд).

// giftPeerTypeOf — тип пира гифткода из domain.Peer (раунд 64).
func giftPeerTypeOf(p domain.Peer) domain.PremiumGiftPeerType {
        if p.Type == domain.PeerTypeChannel {
                return domain.PremiumPeerChannel
        }
        return domain.PremiumPeerUser
}

// execServiceAccountPremium — выдача подписки: получатель — только
// пользователь (канальный premium в модели сервера не существует — команда
// молча игнорируется). Подписка выдаётся premium-сервисом, сервисное
// сообщение messageActionGiftPremium уходит от имени отправителя.
// Раунд 64: дни в сервисном сообщении — точные (months*30 или план), без
// нормализации: клиент рисует и текст («7 месяцев»), и вариант подарка
// (1-5 зелёный «2», 6-11 синий «3», 12+ красный «4»). as_prize=true: вместо
// подписки создаётся гифткод-приз (Premium.CreateGiftCode) — отправитель и
// получатель КОМАНДЫ переносятся в данные гифткода (from/to peer, каждый —
// пользователь или канал); отправитель по умолчанию — 777000; в строку
// получателя записывается прописавший команду пользователь (actorUserID).
// Такое сообщение и открытие ссылки рисуют «Подарочную ссылку» (скрин 2);
// is_giftcode без as_prize — персональный подарок (скрин 1). Активация —
// payments.applyGiftCode либо пересылка сообщения другому пользователю.
// И в режиме подписки, и при активации гифткода срок прибавляется
// к действующей подписке получателя (см. GrantPremiumEntitlement /
// RedeemPremiumGiftCode: старт от max(now, premium_expires_at)).
func (r *Router) execServiceAccountPremium(ctx context.Context, actorUserID, senderID int64, recipient domain.Peer, months int, isGiftcode, asPrize bool, randomID int64, senderPeer domain.Peer) error {
        if r.deps.Premium == nil {
                return fmt.Errorf("premium dependency is not configured")
        }
        if recipient.ID <= 0 {
                return fmt.Errorf("premium recipient is empty")
        }
        if !isGiftcode && recipient.Type != domain.PeerTypeUser {
                return fmt.Errorf("premium recipient must be a user")
        }
        recipientID := recipient.ID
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
        commandKey := fmt.Sprintf("777000cmd:%d:%d:%d:%d", actorUserID, recipientID, months, randomID)
        if isGiftcode {
                // Раунд 64: пира «от»/«для» гифткода. Отправитель — заданный в
                // команде пира (пользователь или канал; «me» — автор), по умолчанию
                // 777000. Строка получателя: is_giftcode — получатель команды;
                // as_prize — прописавший команду пользователь (спецификация
                // раунда 64: «в строку получателя записывается прописавший
                // команду пользователь»).
                codeFrom := domain.Peer{Type: domain.PeerTypeUser, ID: domain.OfficialSystemUserID}
                if senderPeer.Type == domain.PeerTypeUser && senderPeer.ID > 0 {
                        codeFrom = senderPeer
                } else if senderPeer.Type == domain.PeerTypeChannel && senderPeer.ID > 0 {
                        codeFrom = senderPeer
                }
                codeTo := recipient
                if asPrize {
                        codeTo = domain.Peer{Type: domain.PeerTypeUser, ID: actorUserID}
                }
                code, err := r.deps.Premium.CreateGiftCode(ctx, domain.PremiumGiftCodeCreateRequest{
                        Months: months, DurationDays: durationDays, CreatedBy: actorUserID,
                        ActorUserID: actorUserID, Date: now, CommandKey: commandKey,
                        Reason: "777000 service command (is_giftcode)",
                        FromPeerType: giftPeerTypeOf(codeFrom), FromPeerID: codeFrom.ID,
                        ToPeerType: giftPeerTypeOf(codeTo), ToPeerID: codeTo.ID,
                        AsPrize: asPrize,
                })
                if err != nil {
                        return err
                }
                if r.deps.Messages == nil || recipient.Type != domain.PeerTypeUser {
                        // Раунд 64: получателю-каналу приватное сервисное сообщение
                        // не отправляется (как у выдачи звёзд каналу); данные гифткода
                        // уже содержат пира «Кому».
                        return nil
                }
                action := &domain.MessageGiftCodeAction{
                        Days: durationDays,
                        Slug: code.Slug,
                }
                // Раунд 65: поля цен восстановлены и для персональных
                // гифткодов (is_giftcode): без currency/amount/crypto-пары
                // клиент рисовал заглушку «стоимостью 0». Цена — та же
                // crypto-пара TON (звёздная цена плана → нанотон → центы),
                // что и в messageActionGiftPremium прямой выдачи.
                nanoton := domain.PremiumGiftTonNanoton(priceStars)
                action.Currency = "USD"
                action.Amount = domain.GiftTonUsdCents(nanoton)
                action.CryptoCurrency = "TON"
                action.CryptoAmount = nanoton
                if asPrize {
                        // Раунд 62/64: as_prize — сообщение-приз: полная цена приза
                        // (currency/amount/crypto-пара) и via_giveaway — клиент рисует
                        // «Подарочную ссылку» и в сообщении, и при открытии ссылки.
                        action.ViaGiveaway = true
                        if codeFrom.Type == domain.PeerTypeChannel {
                                action.BoostPeer = codeFrom
                        }
                }
                _, err = r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                        SenderUserID:    senderID,
                        RecipientUserID: recipientID,
                        RandomID:        serviceCommandRandomID(),
                        Date:            now,
                        Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService,
                                ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionGiftCode,
                                        GiftCode: action}},
                })
                return err
        }
        if _, _, err := r.deps.Premium.Grant(ctx, domain.PremiumAdminGrantRequest{
                UserID:       recipientID,
                ActorUserID:  actorUserID,
                Months:       months,
                DurationDays: durationDays,
                Date:         now,
                Reason:       "777000 service command",
                CommandKey:   commandKey,
        }); err != nil {
                return err
        }
        if r.deps.Messages == nil {
                return nil
        }
        // Раунд 56: цена подписки — crypto-пара TON «n TON (~ n $)»
        // (звёздная цена плана × GiftStarsNanotonPerStar); клиент собирает
        // заголовок из ActionGiftInbound с un1 = отправитель и рисует блок
        // премиум-подарка по числу месяцев. Раунд 64: дни точные (months*30
        // или план) — клиент рисует вариант подарка по реальному сроку.
        nanoton := domain.PremiumGiftTonNanoton(priceStars)
        _, err := r.deps.Messages.SendPrivateText(ctx, senderID, domain.SendPrivateTextRequest{
                SenderUserID:    senderID,
                RecipientUserID: recipientID,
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
