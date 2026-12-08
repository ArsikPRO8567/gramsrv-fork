-- Раунд 60/2: система подарочных кодов Premium (/premium ... is_giftcode=true).
--
-- Команда /premium в чате с 777000 с флагом is_giftcode=true не выдаёт
-- подписку напрямую, а создаёт одноразовый код (slug). Slug уходит получателю
-- в сервисном сообщении messageActionGiftCode: получатель может активировать
-- код сам (payments.applyGiftCode) или переслать сообщение другому аккаунту —
-- код активирует тот, кто вызвал applyGiftCode первым. Активация создаёт
-- entitlement с источником gift_code и продлевает подписку так же, как
-- выдача через админку.
--
-- slug — непрозрачный URL-safe токен (base64 32 байт ≈ 43 символа); до 64.
-- command_key связывает код с командой выдачи для аудита и идемпотентности.

CREATE TABLE IF NOT EXISTS public.premium_gift_codes (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slug           text        NOT NULL,
    months         integer     NOT NULL,
    duration_days  integer     NOT NULL,
    status         text        NOT NULL DEFAULT 'active',
    created_by     bigint      NOT NULL,
    actor_user_id  bigint      NOT NULL,
    created_at     integer     NOT NULL,
    redeemed_by    bigint      NOT NULL DEFAULT 0,
    redeemed_at    integer     NOT NULL DEFAULT 0,
    command_key    text        NOT NULL DEFAULT '',
    reason         text        NOT NULL DEFAULT '',
    CONSTRAINT premium_gift_codes_months_positive CHECK (months > 0),
    CONSTRAINT premium_gift_codes_days_positive CHECK (duration_days > 0),
    CONSTRAINT premium_gift_codes_status_valid CHECK (status IN ('active', 'redeemed'))
);

CREATE UNIQUE INDEX IF NOT EXISTS premium_gift_codes_slug_uidx
    ON public.premium_gift_codes(slug);
CREATE UNIQUE INDEX IF NOT EXISTS premium_gift_codes_command_key_uidx
    ON public.premium_gift_codes(command_key) WHERE command_key <> '';
CREATE INDEX IF NOT EXISTS premium_gift_codes_created_by_idx
    ON public.premium_gift_codes(created_by, created_at);
