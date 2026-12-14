-- Откат расширенных параметров заморозки (раунд 68).

ALTER TABLE public.account_restrictions
    DROP COLUMN IF EXISTS show_badge,
    DROP COLUMN IF EXISTS block_phone_login,
    DROP COLUMN IF EXISTS reset_sessions;

ALTER TABLE public.users
    DROP COLUMN IF EXISTS phone_number_banned;
