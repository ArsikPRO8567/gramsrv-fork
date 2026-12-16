-- Откат параметра удаления аккаунта (раунд 70).

ALTER TABLE public.users
    DROP COLUMN IF EXISTS username_banned;
