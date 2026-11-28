-- Откат 0203: убрать текстовые колонки грантов из леджеров.
ALTER TABLE public.ton_transactions
    DROP COLUMN IF EXISTS title,
    DROP COLUMN IF EXISTS description;
ALTER TABLE public.channel_stars_transactions
    DROP COLUMN IF EXISTS title,
    DROP COLUMN IF EXISTS description;
ALTER TABLE public.channel_ton_transactions
    DROP COLUMN IF EXISTS title,
    DROP COLUMN IF EXISTS description;
