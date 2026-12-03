-- Раунд 56: розыгрыши Premium-подписок и гифткоды.
--
-- premium_giveaways — запущенный розыгрыш Premium (создаётся при оплате
-- invoices premiums: inputInvoicePremiumGiftCode с purpose
-- inputStorePaymentPremiumGiveaway). Победители выбираются воркером после
-- until_date; каждому победителю создаётся гифткод (gift_codes) и отправляется
-- сервисное сообщение messageActionGiftCode(via_giveaway).
-- Невостребованные призы (подписчиков меньше, чем победных мест) — гифткоды
-- владельцу канала с флагом unclaimed.
--
-- gift_codes — гифткоды Premium: активация payments.applyGiftCode /
-- проверка payments.checkGiftCode. Использовать могут только пользователи
-- и служебные боты.

CREATE TABLE premium_giveaways (
    id bigserial PRIMARY KEY,
    buyer_user_id bigint NOT NULL,
    form_id bigint NOT NULL,
    channel_id bigint NOT NULL,
    launch_message_id int NOT NULL DEFAULT 0,
    random_id bigint NOT NULL DEFAULT 0,
    months int NOT NULL,
    users int NOT NULL,
    until_date int NOT NULL,
    only_new_subscribers boolean NOT NULL DEFAULT false,
    winners_are_visible boolean NOT NULL DEFAULT false,
    prize_description text NOT NULL DEFAULT '',
    countries_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    purpose_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    state text NOT NULL DEFAULT 'active'
        CHECK (state IN ('active', 'completed', 'cancelled')),
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX premium_giveaways_form_key
    ON premium_giveaways (buyer_user_id, form_id);
CREATE INDEX premium_giveaways_due_idx
    ON premium_giveaways (state, until_date, id);

-- Связка призовых транзакций с запуском розыгрыша
-- (starsTransaction.giveaway_post_id).
ALTER TABLE stars_transactions
    ADD COLUMN IF NOT EXISTS giveaway_msg_id int NOT NULL DEFAULT 0;

CREATE TABLE gift_codes (
    slug text PRIMARY KEY,
    creator_user_id bigint NOT NULL DEFAULT 0,
    channel_id bigint NOT NULL DEFAULT 0,
    giveaway_message_id int NOT NULL DEFAULT 0,
    months int NOT NULL,
    days int NOT NULL,
    via_giveaway boolean NOT NULL DEFAULT false,
    unclaimed boolean NOT NULL DEFAULT false,
    source text NOT NULL DEFAULT 'giveaway',
    status text NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'used', 'expired')),
    used_by_user_id bigint,
    used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX gift_codes_creator_idx
    ON gift_codes (creator_user_id, created_at);
