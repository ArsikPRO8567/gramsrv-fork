ALTER TABLE public.bots
    DROP COLUMN IF EXISTS is_popular_bot,
    DROP COLUMN IF EXISTS monthly_users;
