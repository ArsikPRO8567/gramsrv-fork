package domain

// Раунд 55: ценообразование сервисных сообщений messageActionGiftStars /
// messageActionGiftTon по образцу продуктивного сервера.
//
// Эталонный дамп сервисного сообщения (production, 125 звёзд):
//
//      messageActionGiftStars#45d5b021
//        currency='USD'          — фиат в МЕЛКИХ ЕДИНИЦАХ (центы): 187 = $1.87
//        amount=187
//        stars=125
//        crypto_currency='TON'   — цена в нанотонах: 626800000 = 0.6268 TON
//        crypto_amount=626800000
//        transaction_id='stx…'   — публичный id транзакции леджера
//
// Клиент рендерит заголовок цены по crypto-парам («0.63 TON (~ $1.87)»), а
// количество звёзд берёт из поля stars. Валюта XTR в этих сообщениях не
// используется никогда — она давала на форке некорректное «gift worth XTR 500».

// GiftStarsNanotonPerStar — цена одной звезды в нанотонах. Выведена из
// эталонного дамба продуктивного сервера: 626800000 нанотонов / 125 звёзд.
const GiftStarsNanotonPerStar int64 = 5_014_400

// GiftStarsCryptoAmount переводит количество звёзд в нанотоны по серверному
// курсу GiftStarsNanotonPerStar.
func GiftStarsCryptoAmount(stars int64) int64 {
        if stars <= 0 {
                return 0
        }
        return stars * GiftStarsNanotonPerStar
}

// PremiumGiftTonNanoton переводит звёздную цену подписки (план Premium) в
// нанотоны по серверному курсу звезды: подарок Premium в сервисном сообщении
// messageActionGiftPremium (раунд 56) стоит «n TON (~ n $)», где n TON —
// звёздная цена плана × GiftStarsNanotonPerStar.
func PremiumGiftTonNanoton(stars int64) int64 {
        if stars <= 0 {
                return 0
        }
        return stars * GiftStarsNanotonPerStar
}

// GiftTonUsdCents возвращает фиат-эквивалент нанотонов в центах USD
// (мелкие единицы Currency для messageActionGiftStars/GiftTon).
// Округление к ближайшему центу: 626800000 нанотонов → 187 центов ($1.87),
// ровно как в эталонном дампе продуктивного сервера. Целочисленная арифметика
// без переполнения int64 (максимум леджера 1e15 нанотонов = 1e6 TON).
func GiftTonUsdCents(nanoton int64) int64 {
        if nanoton <= 0 {
                return 0
        }
        whole := nanoton / 1_000_000_000 // целые TON
        rem := nanoton % 1_000_000_000
        // rate 298 центов за TON; остаток — округление к ближайшему центу.
        cents := whole*298 + (rem*298+500_000_000)/1_000_000_000
        if cents < 1 {
                return 1
        }
        return cents
}
