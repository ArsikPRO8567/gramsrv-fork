-- Откат раунда 64: удаление пиров «от»/«для» и флага as_prize у гифткодов.
DROP INDEX IF EXISTS public.premium_gift_codes_to_peer_idx;
DROP INDEX IF EXISTS public.premium_gift_codes_from_peer_idx;
ALTER TABLE public.premium_gift_codes
    DROP COLUMN IF EXISTS as_prize,
    DROP COLUMN IF EXISTS to_peer_id,
    DROP COLUMN IF EXISTS to_peer_type,
    DROP COLUMN IF EXISTS from_peer_id,
    DROP COLUMN IF EXISTS from_peer_type;
