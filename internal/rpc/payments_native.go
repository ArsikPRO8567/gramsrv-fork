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
        "strconv"
        "strings"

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

// Раунд 60: путь раундов 57-59 (native_provider/tokenize_url на публичном
// Web-слушателе) удалён вместе с константой paymentTokenizePath и
// paymentCardNativeParams — сервер сам выступает платёжным сервером.

// fiatStarsPaymentForm — форма фиатной покупки звёзд / розыгрыша.
// Нативный ввод (раунд 57): без URL, can_save_credentials + password_missing.
// Раунд 60: форма без native_provider — сервер сам является платёжным
// сервером. Клиент рисует свой legacy-ввод карты и присылает реквизиты по
// MTProto (sendPaymentForm/inputPaymentCredentials, JSON card_number/…),
// разбор и проверку выполняет parsePaymentCardData + validatePaymentCredentials
// против рабочих реквизитов админки; ни stripe, ни smartglocal, ни внешний
// tokenize-эндпоинт не задействованы (раунды 57-59 падали: «Invalid
// Publishable Key», затем «Не удалось соединиться с платёжным сервером»,
// когда публичный HTTPS-корень был недоступен телефону). Покупку обслуживает
// Premium Bot (bot_id = premium bot).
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
        out.SetCanSaveCredentials(true)
        out.SetPasswordMissing(true)
        // Раунд 60: сервер сам выступает платёжным сервером. Никакого
        // native_provider/tokenize_url: клиент показывает встроенную форму ввода
        // карты (канонический legacy-поток Telegram) и отправляет реквизиты по
        // MTProto в payments.sendPaymentForm (inputPaymentCredentials, DataJSON
        // с card_number/card_exp_month/card_exp_year/card_cvc). Внешний
        // платёжный SDK не участвует — «клиент -> платёжный сервер» не покидает
        // наш бэкенд: валидация карты (Луна/срок), проверка против рабочих
        // реквизитов админки и сохранение реквизита — validatePaymentCredentials
        // (parsePaymentCardData ниже). Путь раундов 57-59 (native_provider=
        // stripe/smartglocal + tokenize_url на публичном Web-слушателе) удалён:
        // клиент не всегда имел HTTPS-доступ к публичному корню («Не удалось
        // соединиться с платёжным сервером»). Покупку обслуживает Premium Bot.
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
