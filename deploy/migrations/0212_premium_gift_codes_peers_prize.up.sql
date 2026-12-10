-- Раунд 64: пира-отправитель и пира-получатель гифткода Premium и флаг as_prize.
--
-- premium_gift_codes дополняется типизированными пирами «от» и «для» (каждый —
-- пользователь или канал) и флагом «как приз». Данные переносятся в
-- payments.checkedGiftCode: from_id («От», пользователь или канал — канал
-- уходит в chats), to_id («Кому») и via_giveaway (интерфейс «Подарочная
-- ссылка», скрин 2) — персональные коды (is_giftcode) остаются без via_giveaway
-- (интерфейс «Вам подарили», скрин 1). См.
-- https://corefork.telegram.org/api/links#premium-giftcode-links и
-- https://corefork.telegram.org/api/giveaways.

ALTER TABLE public.premium_gift_codes
    ADD COLUMN IF NOT EXISTS from_peer_type text NOT NULL DEFAULT 'user'
        CHECK (from_peer_type IN ('user', 'channel')),
    ADD COLUMN IF NOT EXISTS from_peer_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS to_peer_type text NOT NULL DEFAULT 'user'
        CHECK (to_peer_type IN ('user', 'channel')),
    ADD COLUMN IF NOT EXISTS to_peer_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS as_prize boolean NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS premium_gift_codes_from_peer_idx
    ON public.premium_gift_codes(from_peer_id, created_at DESC)
    WHERE from_peer_id <> 0;
CREATE INDEX IF NOT EXISTS premium_gift_codes_to_peer_idx
    ON public.premium_gift_codes(to_peer_id, created_at DESC)
    WHERE to_peer_id <> 0;
