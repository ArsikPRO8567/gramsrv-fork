-- Раунд 60/2: предоплаченные розыгрыши каналов (prepaidGiveaway /
-- prepaidStarsGiveaway, corefork constructors).
--
-- Розыгрыш можно оплатить заранее (админка сервера либо покупатель вне
-- канала): запись попадает в эту таблицу и видна администраторам канала в
-- stats.getBoostsStatus как payments.prepaidGiveaway (Premium, months) или
-- payments.prepaidStarsGiveaway (Stars, stars+boosts). Запуск розыгрыша
-- выполняет администратор канала через payments.launchPrepaidGiveaway: строка
-- помечается consumed=true, giveaway_msg_id указывает на карточку запуска в
-- канале. Неизрасходованные строки никогда не исчезают из статуса молча:
-- consumed-строки фильтруются при выборке.

CREATE TABLE IF NOT EXISTS public.channel_prepaid_giveaways (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id     bigint      NOT NULL,
    kind           text        NOT NULL,
    months         integer     NOT NULL DEFAULT 0,
    stars          bigint      NOT NULL DEFAULT 0,
    quantity       integer     NOT NULL,
    boosts         integer     NOT NULL DEFAULT 0,
    payer_user_id  bigint      NOT NULL DEFAULT 0,
    date           integer     NOT NULL,
    consumed       boolean     NOT NULL DEFAULT false,
    giveaway_msg_id integer    NOT NULL DEFAULT 0,
    launched_by    bigint      NOT NULL DEFAULT 0,
    launched_at    integer     NOT NULL DEFAULT 0,
    CONSTRAINT channel_prepaid_giveaways_kind_valid CHECK (kind IN ('premium', 'stars')),
    CONSTRAINT channel_prepaid_giveaways_quantity_positive CHECK (quantity > 0),
    CONSTRAINT channel_prepaid_giveaways_premium_shape CHECK (
        (kind = 'premium' AND months > 0 AND stars = 0) OR
        (kind = 'stars' AND months = 0 AND stars > 0))
);

CREATE INDEX IF NOT EXISTS channel_prepaid_giveaways_open_idx
    ON public.channel_prepaid_giveaways(channel_id, date)
    WHERE consumed = false;
CREATE INDEX IF NOT EXISTS channel_prepaid_giveaways_channel_idx
    ON public.channel_prepaid_giveaways(channel_id);
