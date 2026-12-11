package rpc

// Раунд 56: нативный ввод реквизитов вместо веб-страницы оплаты.
//
// Клиенты Telegram умеют сами показывать форму ввода карты и сохранять
// реквизиты в аккаунт (payments.getSavedInfo / inputPaymentCredentialsSaved).
// Сервер принимает оплату ТОЛЬКО картой из рабочих реквизитов, добавленных
// в админке («Звёзды и Premium»). Форма фиатной оплаты больше не содержит
// URL веб-страницы: канSave_credentials = true, password_missing = true —
// клиент открывает нативный ввод и шлёт sendPaymentForm с данными карты
// или сохранённым реквизитом.

import (
        "context"
        "encoding/json"
        "errors"
        "net"
        "net/url"
        "os"
        "strconv"
        "strings"
        "sync"
        "time"

        "github.com/iamxvbaba/td/tg"

        "go.uber.org/zap"

        "telesrv/internal/domain"
        "telesrv/internal/store"
)

// starsOptionsSource — источник настроенных вариантов покупки звёзд
// (store.PaymentCardsStore в проде; nil/пусто → встроенные значения).
type starsOptionsSource interface {
        StarsPurchaseOptions(ctx context.Context) ([]domain.StarsPurchaseOption, error)
}

// configuredStarsPurchaseOptions возвращает включённые опции нужного вида
// из админ-настроек; пустая настройка даёт fallback на встроенный список.
func (r *Router) configuredStarsPurchaseOptions(ctx context.Context, kind domain.StarsPurchaseOptionKind) ([]domain.StarsPurchaseOption, bool) {
        source, ok := r.deps.PaymentCards.(starsOptionsSource)
        if !ok || r.deps.PaymentCards == nil {
                return nil, false
        }
        options, err := source.StarsPurchaseOptions(ctx)
        if err != nil {
                return nil, false
        }
        out := make([]domain.StarsPurchaseOption, 0, len(options))
        for _, option := range options {
                if option.Kind == kind && option.Enabled {
                        out = append(out, option)
                }
        }
        if len(out) == 0 {
                return nil, false
        }
        return out, true
}

// devStarsTopupOptions — варианты покупки звёзд (админ-настройка или default).
func (r *Router) devStarsTopupOptions(ctx context.Context) []tg.StarsTopupOption {
        if configured, ok := r.configuredStarsPurchaseOptions(ctx, domain.StarsOptionTopup); ok {
                out := make([]tg.StarsTopupOption, 0, len(configured))
                for _, option := range configured {
                        out = append(out, tg.StarsTopupOption{
                                Stars: option.Stars, Currency: option.Currency, Amount: option.Amount,
                        })
                }
                return out
        }
        return []tg.StarsTopupOption{
                {Stars: 1000, Currency: "USD", Amount: 99},
                {Stars: 2500, Currency: "USD", Amount: 199},
                {Stars: 5000, Currency: "USD", Amount: 399},
        }
}

// devStarsGiftOptions — варианты подарка звёзд другу.
func (r *Router) devStarsGiftOptions(ctx context.Context) []tg.StarsGiftOption {
        // No store_product is advertised: telesrv has no Google/Apple product and
        // sideloaded Android clients must use the invoice checkout path.
        if configured, ok := r.configuredStarsPurchaseOptions(ctx, domain.StarsOptionGift); ok {
                out := make([]tg.StarsGiftOption, 0, len(configured))
                for _, option := range configured {
                        out = append(out, tg.StarsGiftOption{
                                Stars: option.Stars, Currency: option.Currency, Amount: option.Amount,
                        })
                }
                return out
        }
        return []tg.StarsGiftOption{
                {Stars: 1000, Currency: "USD", Amount: 99},
                {Stars: 2500, Currency: "USD", Amount: 199},
                {Stars: 5000, Currency: "USD", Amount: 399},
        }
}

// devStarsGiveawayOptions — варианты розыгрыша звёзд с делёжками победителей.
func (r *Router) devStarsGiveawayOptions(ctx context.Context) []tg.StarsGiveawayOption {
        if configured, ok := r.configuredStarsPurchaseOptions(ctx, domain.StarsOptionGiveaway); ok {
                out := make([]tg.StarsGiveawayOption, 0, len(configured))
                for _, option := range configured {
                        item := tg.StarsGiveawayOption{
                                Stars: option.Stars, YearlyBoosts: option.YearlyBoosts,
                                Currency: option.Currency, Amount: option.Amount,
                        }
                        for _, winner := range option.Winners {
                                item.Winners = append(item.Winners, tg.StarsGiveawayWinnersOption{
                                        Users: winner.Users, PerUserStars: winner.PerUserStars,
                                })
                        }
                        out = append(out, item)
                }
                return out
        }
        return []tg.StarsGiveawayOption{
                {Default: true, Stars: 1000, YearlyBoosts: 4, Currency: "USD", Amount: 99, Winners: []tg.StarsGiveawayWinnersOption{
                        {Default: true, Users: 1, PerUserStars: 1000}, {Users: 2, PerUserStars: 500},
                        {Users: 5, PerUserStars: 200}, {Users: 10, PerUserStars: 100},
                }},
                {Stars: 2500, YearlyBoosts: 10, Currency: "USD", Amount: 199, Winners: []tg.StarsGiveawayWinnersOption{
                        {Default: true, Users: 1, PerUserStars: 2500}, {Users: 5, PerUserStars: 500}, {Users: 10, PerUserStars: 250},
                }},
                {Stars: 5000, YearlyBoosts: 20, Currency: "USD", Amount: 399, Winners: []tg.StarsGiveawayWinnersOption{
                        {Default: true, Users: 1, PerUserStars: 5000}, {Users: 5, PerUserStars: 1000}, {Users: 10, PerUserStars: 500},
                }},
        }
}

// paymentsServicerBotID — бот, обслуживающий покупки (Premium Bot).
func (r *Router) paymentsServicerBotID() int64 {
        if r.deps.Premium != nil {
                return r.deps.Premium.BotUserID()
        }
        return domain.PremiumBotConfiguredUserID()
}

// Раунд 61 (регрессия полей ввода реквизитов восстановлена): форма снова
// несёт native_provider="smartglocal" + native_params.tokenize_url — только
// так клиент рисует встроенные поля ввода карты (путь раунда 60 без
// native_provider клиент вообще не рисовал поля ввода). Платёжным сервером
// при этом выступает сам сервер: tokenize_url указывает на СВОЙ HTTPS-эндпоинт
// /x.smart-glocal.com/cds/v1/tokenize/card на публичном Web-слушателе
// (internal/web/payment_tokenize.go), токен — контейнер реквизитов
// (domain.EncodePaymentCardToken), валидация против рабочих реквизитов
// админки — validatePaymentCredentials в payments.sendPaymentForm. Ни stripe,
// ни smartglocal-инфраструктура не задействованы.

// paymentTokenizePath — путь на публичном Web-слушателе, на который клиент
// шлёт реквизиты карты. Имя выбрано так, чтобы полный URL оканчивался на
// ".smart-glocal.com/cds/v1/tokenize/card" — клиент Telegram Android
// (PaymentFormActivity) использует override только при совпадении суффикса.
const paymentTokenizePath = "/x.smart-glocal.com/cds/v1/tokenize/card"

// paymentTokenizeBaseURL — публичный HTTPS-корень токенизации:
// cfg.PaymentsBaseURL (раунд 64: локальный платёжный сервер,
// TELESRV_PAYMENTS_BASE_URL), иначе cfg.PaymentTokenizeURL, иначе
// cfg.PublicBaseURL. Пусто (не задано) — "".
//
// Раунд 65: корни с wildcard/loopback-хостом (0.0.0.0, [::], localhost,
// 127.0.0.1, ::1) нормализуются для клиента: хост заменяется на IPv4-адрес
// сервера в локальной сети, а схема принудительно http (локальный
// Web-слушатель токенизации — plain HTTP). Конфиг вида
// TELESRV_PAYMENTS_BASE_URL=0.0.0.0:3030 превращается в
// http://192.168.x.x:3030 — телефон из той же Wi-Fi сети может открыть
// такой URL, тогда как «https://0.0.0.0:3030» для клиента недостижим
// (0.0.0.0 — это сам телефон, ошибка «платёжный сервер недоступен»).
// Корни с реальным доменом/адресом не изменяются.
func (r *Router) paymentTokenizeBaseURL() string {
        for _, root := range []string{r.cfg.PaymentsBaseURL, r.cfg.PaymentTokenizeURL, r.cfg.PublicBaseURL} {
                trimmed := strings.TrimRight(strings.TrimSpace(root), "/")
                if trimmed == "" {
                        continue
                }
                if resolved := clientReachablePaymentRoot(trimmed); resolved != "" {
                        return resolved
                }
                return trimmed
        }
        return ""
}

// clientReachablePaymentRoot переписывает локальный корень токенизации в
// доступный с клиента URL. Возвращаемое значение: "" — корень не локальный,
// оставить как есть; иначе — новый корень. Изменяется ТОЛЬКО хост
// wildcard/loopback (на LAN-IPv4 сервера) и схема (на http для локальных
// корней: Web-слушатель не обслуживает TLS).
func clientReachablePaymentRoot(root string) string {
        // Форма без схемы («0.0.0.0:3030» из .env) не парсится как URL —
        // приводим к https-форме так же, как links.NormalizeBaseURL.
        if !strings.Contains(root, "://") {
                root = "https://" + root
        }
        parsed, err := url.Parse(root)
        if err != nil {
                return ""
        }
        host := parsed.Hostname()
        if !isWildcardOrLoopbackHost(host) {
                return ""
        }
        ip := outboundLANIPv4()
        if ip == "" {
                // Локальных интерфейсов не нашлось — оставить вход как есть,
                // но без TLS (Web-слушатель plain HTTP): локальный тест хотя бы
                // с того же хоста продолжит работать по 127.0.0.1/localhost.
                ip = host
        }
        rebuilt := url.URL{Scheme: "http", Host: urlJoinHostPort(ip, parsed.Port()), Path: parsed.Path}
        return strings.TrimRight(rebuilt.String(), "/")
}

// isWildcardOrLoopbackHost — хост, с которого клиент физически не может
// открыть URL (0.0.0.0/[::] — «все интерфейсы»), либо loopback.
func isWildcardOrLoopbackHost(host string) bool {
        switch strings.ToLower(strings.TrimSpace(host)) {
        case "", "0.0.0.0", "::", "::1", "localhost", "127.0.0.1":
                return true
        }
        return false
}

func urlJoinHostPort(ip, port string) string {
        host := ip
        if strings.Contains(ip, ":") {
                host = "[" + ip + "]"
        }
        if port == "" {
                return host
        }
        return host + ":" + port
}

// lanIPCache кеширует найденный LAN-адрес на 30 секунд: интерфейсы могут
// подниматься уже после старта сервера (Wi-Fi, DHCP), а опрос net.Interfaces
// на каждый платёжный URL не нужен.
var lanIPCache struct {
        mu      sync.Mutex
        ip      string
        fetched time.Time
}

// outboundLANIPv4 — IPv4-адрес хоста, доступный клиентам локальной сети
// (предпочтение приватным диапазонам RFC1918: 10/8, 172.16/12, 192.168/16).
// Раунд 67: в первую очередь берётся адрес интерфейса с маршрутом по
// умолчанию (/proc/net/route) — перечисление интерфейсов могло вернуть
// docker0/br-* (172.17+/16) или VPN-туннель раньше реального LAN-адаптера,
// и телефон получал недостижимый tokenize_url. Диапазон 198.18/15
// (benchmarking, fake-IP туннели) исключён и из приватных, и из запасных.
// Пустая строка, если адресов нет.
func outboundLANIPv4() string {
        lanIPCache.mu.Lock()
        defer lanIPCache.mu.Unlock()
        if lanIPCache.ip != "" && time.Since(lanIPCache.fetched) < 30*time.Second {
                return lanIPCache.ip
        }
        defaultIface := defaultRouteInterfaceName()
        ip := ""
        defaultIP := ""
        fallback := ""
        if interfaces, err := net.Interfaces(); err == nil {
                for _, iface := range interfaces {
                        if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
                                continue
                        }
                        addrs, addrErr := iface.Addrs()
                        if addrErr != nil {
                                continue
                        }
                        for _, addr := range addrs {
                                ipNet, ok := addr.(*net.IPNet)
                                if !ok {
                                        continue
                                }
                                v4 := ipNet.IP.To4()
                                if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || isBenchmarkIPv4(v4) {
                                        continue
                                }
                                switch {
                                case isPrivateIPv4(v4) && iface.Name == defaultIface && defaultIP == "":
                                        defaultIP = v4.String()
                                case isPrivateIPv4(v4) && ip == "":
                                        ip = v4.String()
                                case fallback == "":
                                        fallback = v4.String()
                                }
                        }
                }
        }
        if defaultIP != "" {
                ip = defaultIP
        }
        if ip == "" {
                ip = fallback
        }
        lanIPCache.ip = ip
        lanIPCache.fetched = time.Now()
        return ip
}

// defaultRouteInterfaceName — имя интерфейса с маршрутом по умолчанию
// (Linux /proc/net/route); "" — не найдено или не Linux.
func defaultRouteInterfaceName() string {
        data, err := os.ReadFile("/proc/net/route")
        if err != nil {
                return ""
        }
        for _, line := range strings.Split(string(data), "\n")[1:] {
                fields := strings.Fields(line)
                // Destination (поле 1) == 00000000 — маршрут по умолчанию.
                if len(fields) >= 8 && fields[1] == "00000000" {
                        return fields[0]
                }
        }
        return ""
}

// isBenchmarkIPv4 — 198.18.0.0/15 (RFC2544): диапазон benchmarking-адресов,
// который используется fake-IP VPN-туннелями и физически недоступен клиентам.
func isBenchmarkIPv4(ip net.IP) bool {
        octets := ip.To4()
        if octets == nil {
                return false
        }
        return octets[0] == 198 && (octets[1] == 18 || octets[1] == 19)
}

func isPrivateIPv4(ip net.IP) bool {
        octets := ip.To4()
        if octets == nil {
                return false
        }
        switch {
        case octets[0] == 10:
                return true
        case octets[0] == 172 && octets[1] >= 16 && octets[1] <= 31:
                return true
        case octets[0] == 192 && octets[1] == 168:
                return true
        }
        return false
}

// paymentCardNativeParams — общий набор native_params для нативного ввода
// карты: smartglocal-токенизация на собственном эндпоинте, страна и индекс
// отключены, имя владельца включено, Google Pay скрыт. Пустая строка —
// корень токенизации не настроен.
func (r *Router) paymentCardNativeParams() string {
        root := r.paymentTokenizeBaseURL()
        if root == "" {
                return ""
        }
        return `{"tokenize_url": "` + root + paymentTokenizePath + `", "public_token": "telesrv-local", "need_country": false, "need_zip": false, "need_cardholder_name": true, "google_pay_hidden": true}`
}

// setPaymentCardNativeFields проставляет на фиатную форму нативный ввод
// карты (раунд 61): smartglocal-провайдер + собственный tokenize_url.
func (r *Router) setPaymentCardNativeFields(out *tg.PaymentsPaymentForm) {
        out.SetCanSaveCredentials(true)
        out.SetPasswordMissing(true)
        out.SetNativeProvider("smartglocal")
        if params := r.paymentCardNativeParams(); params != "" {
                out.SetNativeParams(tg.DataJSON{Data: params})
                return
        }
        // Корень токенизации не настроен — native_params без tokenize_url:
        // клиент всё равно нарисует поля ввода (нужны хотя бы имя владельца),
        // а отправка вернёт валидационную ошибку сервера.
        out.SetNativeParams(tg.DataJSON{Data: `{"need_country": false, "need_zip": false, "need_cardholder_name": true, "google_pay_hidden": true}`})
}

// fiatStarsPaymentForm — форма фиатной покупки звёзд / розыгрыша.
// Нативный ввод карты (раунды 57-59, восстановлен в 61): can_save_credentials
// + password_missing + native_provider="smartglocal" с tokenize_url на
// собственный HTTPS-эндпоинт. Клиент рисует поля ввода, POST-ит реквизиты
// на наш tokenize (internal/web/payment_tokenize.go) и возвращает токен в
// payments.sendPaymentForm (inputPaymentCredentials) — разбор и проверку
// выполняет parsePaymentCardData + validatePaymentCredentials против рабочих
// реквизитов админки. Покупку обслуживает Premium Bot (bot_id = premium bot).
func (r *Router) fiatStarsPaymentForm(
        ctx context.Context,
        buyerUserID int64,
        form domain.StarsPurchaseForm,
        title, description string,
        users []domain.User,
) *tg.PaymentsPaymentForm {
        botID := r.paymentsServicerBotID()
        botUser := domain.PremiumBotUser()
        hasBot := false
        for _, user := range users {
                hasBot = hasBot || user.ID == botID
        }
        if !hasBot {
                users = append(users, botUser)
        }
        invoice := tg.Invoice{
                Test: true, Currency: form.Currency,
                Prices: []tg.LabeledPrice{{Label: title, Amount: form.Amount}},
        }
        out := &tg.PaymentsPaymentForm{
                FormID: form.FormID,
                BotID:  botID,
                Title:  title, Description: description,
                Invoice:    invoice,
                ProviderID: botID,
                Users:      tgUsersForViewer(buyerUserID, users),
        }
        // Сохранённые реквизиты пользователя (нативный ввод + сохранение в аккаунт):
        // клиент показывает «оплатить сохранённой картой» без повторного ввода.
        if storeSvc, ok := r.savedCredentialsStore(); ok {
                if saved, err := storeSvc.ListSavedCredentials(ctx, buyerUserID); err == nil && len(saved) > 0 {
                        credentials := make([]tg.PaymentSavedCredentialsCard, 0, len(saved))
                        for _, item := range saved {
                                credentialsTitle := item.Title
                                if credentialsTitle == "" {
                                        credentialsTitle = domain.MaskedCardNumber(item.CardNumber)
                                }
                                credentials = append(credentials, tg.PaymentSavedCredentialsCard{ID: item.CredentialID, Title: credentialsTitle})
                        }
                        out.SavedCredentials = credentials
                }
        }
        // Раунд 61: нативный ввод карты восстановлен — native_provider=
        // "smartglocal" + tokenize_url на СВОЙ эндпоинт на публичном
        // Web-слушателе. Платёжный сервер — сам сервер: клиент POST-ит
        // реквизиты на наш /x.smart-glocal.com/cds/v1/tokenize/card, получает
        // opaque-токен и присылает его в payments.sendPaymentForm
        // (inputPaymentCredentials); валидация против рабочих реквизитов
        // админки — validatePaymentCredentials (parsePaymentCardData ниже).
        r.setPaymentCardNativeFields(out)
        return out
}

// ---- проверка реквизитов ----

// paymentCardInput — разобранные данные карты из DataJSON клиента.
type paymentCardInput struct {
        Number    string
        ExpMonth  int
        ExpYear   int
        CVC       string
        CardTitle string
}

// parseDevPaymentCredential распознаёт синтетический реквизит веб-чекаута
// раунда 60: {"type":"telesrv_dev","form_id":"123"}. Возвращает form_id и
// true, если payload имеет ровно эту форму; любой другой JSON (включая
// карточные данные нативного ввода) — false, и дальше работает обычный
// parsePaymentCardData.
func parseDevPaymentCredential(dataJSON string) (int64, bool) {
        var payload struct {
                Type   string `json:"type"`
                FormID string `json:"form_id"`
        }
        if err := json.Unmarshal([]byte(dataJSON), &payload); err != nil {
                return 0, false
        }
        if payload.Type != "telesrv_dev" {
                return 0, false
        }
        formID, err := strconv.ParseInt(strings.TrimSpace(payload.FormID), 10, 64)
        if err != nil || formID <= 0 {
                return 0, false
        }
        return formID, true
}

// parsePaymentCardData достаёт реквизиты карты из JSON, который клиент
// передаёт в inputPaymentCredentials.data. Поддержаны раскладки ключей
// Telegram Desktop и Android (card_number/number, expire/card_exp и т.д.).
func parsePaymentCardData(dataJSON string) (paymentCardInput, bool) {
        raw := strings.TrimSpace(dataJSON)
        if raw == "" || raw[0] != '{' {
                return paymentCardInput{}, false
        }
        var payload map[string]any
        if err := json.Unmarshal([]byte(raw), &payload); err != nil {
                return paymentCardInput{}, false
        }
        // Раунд 59: smartglocal-токенизация на собственном эндпоинте — клиент
        // возвращает {"token":"sc1_...","type":"card"}; реквизиты разворачиваются
        // из токена (см. domain.EncodePaymentCardToken/DecodePaymentCardToken).
        if token, ok := payload["token"].(string); ok {
                decoded, decodedOK := domain.DecodePaymentCardToken(token)
                if !decodedOK {
                        return paymentCardInput{}, false
                }
                number := domain.NormalizeCardNumber(decoded.Number)
                if !domain.ValidCardNumber(number) {
                        return paymentCardInput{}, false
                }
                expYear := decoded.ExpYear
                if expYear > 0 && expYear < 100 {
                        expYear += 2000
                }
                return paymentCardInput{Number: number, ExpMonth: decoded.ExpMonth, ExpYear: expYear, CVC: decoded.CVC}, true
        }
        stringField := func(keys ...string) string {
                for _, key := range keys {
                        if value, ok := payload[key]; ok {
                                switch typed := value.(type) {
                                case string:
                                        return typed
                                case float64:
                                        return strconv.FormatInt(int64(typed), 10)
                                }
                        }
                }
                return ""
        }
        intField := func(keys ...string) int {
                for _, key := range keys {
                        if value, ok := payload[key]; ok {
                                switch typed := value.(type) {
                                case float64:
                                        return int(typed)
                                case string:
                                        if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
                                                return parsed
                                        }
                                }
                        }
                }
                return 0
        }
        number := domain.NormalizeCardNumber(stringField("card_number", "cardNumber", "number", "card", "credit_card_number"))
        if !domain.ValidCardNumber(number) {
                return paymentCardInput{}, false
        }
        // Раунд 60: legacy-ввод официальных клиентов шлёт card_* ключи,
        // веб-чеккаут и tdesktop — также expiration_month/expiration_year;
        // принимаем обе раскладки.
        card := paymentCardInput{
                Number:    number,
                ExpMonth:  intField("expire_month", "card_exp_month", "cardExpMonth", "card_expiry_month", "expiry_month", "exp_month", "expiration_month"),
                ExpYear:   intField("expire_year", "card_exp_year", "cardExpYear", "card_expiry_year", "expiry_year", "exp_year", "expiration_year"),
                CVC:       strings.TrimSpace(stringField("cvc", "cvv", "card_cvc", "cVV2", "security_code")),
                CardTitle: strings.TrimSpace(stringField("card_title", "cardTitle", "title")),
        }
        // Двузначный год приводим к четырёхзначному (28 → 2028).
        if card.ExpYear > 0 && card.ExpYear < 100 {
                card.ExpYear += 2000
        }
        return card, true
}

// enabledPaymentCards — рабочий список реквизитов (админ-настройка).
func (r *Router) enabledPaymentCards(ctx context.Context) ([]domain.PaymentCardCredential, error) {
        cards, ok := r.deps.PaymentCards.(interface {
                ListEnabledCards(ctx context.Context) ([]domain.PaymentCardCredential, error)
        })
        if !ok || r.deps.PaymentCards == nil {
                return nil, domain.ErrPaymentCardRejected
        }
        list, err := cards.ListEnabledCards(ctx)
        if err != nil {
                return nil, err
        }
        return list, nil
}

// cardMatchesAcceptedList — карта входит в рабочие реквизиты админки.
func cardMatchesAcceptedList(cards []domain.PaymentCardCredential, card paymentCardInput) bool {
        for _, accepted := range cards {
                if domain.CardAccepts(accepted, card.Number, card.ExpMonth, card.ExpYear, card.CVC) {
                        return true
                }
        }
        return false
}

// savedCredentialsStore — доступ к сохранённым реквизитам.
func (r *Router) savedCredentialsStore() (store.PaymentCardsStore, bool) {
        if r.deps.PaymentCards == nil {
                return nil, false
        }
        _, ok := r.deps.PaymentCards.(store.PaymentCardsStore)
        if !ok {
                return nil, false
        }
        return r.deps.PaymentCards.(store.PaymentCardsStore), true
}

// validatePaymentCredentials проверяет реквизиты sendPaymentForm:
//   - inputPaymentCredentialsSaved: сохранённый реквизит пользователя,
//     чей номер всё ещё входит в рабочие реквизиты;
//   - inputPaymentCredentials: данные карты из нативного ввода клиента;
//     при save=true реквизит сохраняется в аккаунт пользователя.
//
// Возвращает маскированный номер для логов/квитанций.
func (r *Router) validatePaymentCredentials(ctx context.Context, userID int64, credentials tg.InputPaymentCredentialsClass) (paymentCardInput, error) {
        switch typed := credentials.(type) {
        case *tg.InputPaymentCredentialsSaved:
                if typed == nil || typed.ID == "" {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                storeSvc, ok := r.savedCredentialsStore()
                if !ok {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                saved, found, err := storeSvc.SavedCredential(ctx, userID, typed.ID)
                if err != nil || !found {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                card := paymentCardInput{Number: saved.CardNumber, CardTitle: saved.Title}
                cards, err := r.enabledPaymentCards(ctx)
                if err != nil || !cardMatchesAcceptedList(cards, card) {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                return card, nil
        case *tg.InputPaymentCredentials:
                if typed == nil {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                // Раунд 60: синтетический реквизит веб-чекаута
                // {type:"telesrv_dev", form_id} — сервер сам выступает платёжным
                // провайдером. Принимается только при наличии свежей успешной
                // серверной валидации формы (POST /payments/dev-stars): карточные
                // данные не ходят по MTProto, приёмник обязан ссылаться на
                // проверенную форму.
                if formID, ok := parseDevPaymentCredential(typed.Data.Data); ok {
                        if !r.devPaymentValidated(formID, r.clock.Now()) {
                                return paymentCardInput{}, domain.ErrPaymentCardRejected
                        }
                        return paymentCardInput{}, nil
                }
                card, ok := parsePaymentCardData(typed.Data.Data)
                if !ok {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                cards, err := r.enabledPaymentCards(ctx)
                if err != nil {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                if !cardMatchesAcceptedList(cards, card) {
                        return paymentCardInput{}, domain.ErrPaymentCardRejected
                }
                // Сохранение реквизита в аккаунт: клиент передал save=true.
                if typed.Save {
                        if storeSvc, ok := r.savedCredentialsStore(); ok {
                                title := card.CardTitle
                                if title == "" {
                                        title = domain.MaskedCardNumber(card.Number)
                                }
                                credentialID := "card_" + domain.NewStarsTransactionID(false)[6:26]
                                _, _ = storeSvc.SaveCredential(ctx, userID, credentialID, title, card.Number, int(r.clock.Now().Unix()))
                        }
                }
                return card, nil
        default:
                return paymentCardInput{}, domain.ErrPaymentCardRejected
        }
}

// ---- payments.getSavedInfo / payments.clearSavedInfo ----

func (r *Router) onPaymentsGetSavedInfo(ctx context.Context) (*tg.PaymentsSavedInfo, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        // По TL-схеме payments.savedInfo несёт только флаг has_saved_credentials
        // (адресную информацию saved_info сервер не хранит). Список сохранённых
        // карт клиент получает в самой форме оплаты (paymentForm.saved_credentials).
        out := &tg.PaymentsSavedInfo{}
        if storeSvc, ok := r.savedCredentialsStore(); ok {
                saved, err := storeSvc.ListSavedCredentials(ctx, userID)
                if err == nil && len(saved) > 0 {
                        out.SetHasSavedCredentials(true)
                }
        }
        return out, nil
}

func (r *Router) onPaymentsClearSavedInfo(ctx context.Context, req *tg.PaymentsClearSavedInfoRequest) (tg.BoolClass, error) {
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if req != nil && req.Credentials {
                if storeSvc, ok := r.savedCredentialsStore(); ok {
                        if err := storeSvc.DeleteSavedCredentials(ctx, userID); err != nil && !errors.Is(err, domain.ErrPaymentCardNotFound) {
                                return nil, internalErr()
                        }
                }
        }
        return &tg.BoolTrue{}, nil
}

// ---- квитанция об оплате в чате Premium Bot ----

// sendPremiumBotPaymentReceipt — сервисное сообщение messageActionPaymentSent
// в диалоге покупателя с обслуживающим ботом (Premium Bot): «покупку
// обслуживает Premium Bot, следовательно туда придет сервисное сообщение».
func (r *Router) sendPremiumBotPaymentReceipt(ctx context.Context, buyerUserID int64, currency string, amount int64) {
        if r.deps.Messages == nil || buyerUserID <= 0 {
                return
        }
        botID := r.paymentsServicerBotID()
        if botID <= 0 || botID == buyerUserID {
                return
        }
        media := &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
                Kind: domain.MessageServiceActionPaymentSent,
                PaymentSent: &domain.MessagePaymentSentAction{
                        Currency: currency, TotalAmount: amount,
                },
        }}
        req := domain.SendPrivateTextRequest{
                SenderUserID: buyerUserID, RecipientUserID: botID,
                RandomID: receiptRandomID(buyerUserID), Date: int(r.clock.Now().Unix()),
                Media: media, OriginUserID: buyerUserID,
        }
        if _, err := r.deps.Messages.SendPrivateText(ctx, buyerUserID, req); err != nil {
                // Квитанция не должна ломать саму покупку.
                r.log.Warn("payment receipt delivery failed", zap.Int64("user_id", buyerUserID), zap.Error(err))
        }
}

func receiptRandomID(buyerUserID int64) int64 {
        // Стабильный «случайный» id: одна покупка — одна квитанция на чат
        // (повторные вызовы не дублируют сообщение).
        return -buyerUserID - 710000000000
}
