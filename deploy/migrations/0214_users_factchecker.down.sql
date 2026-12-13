-- Откат миграции 0214: удаление флага factchecker.
ALTER TABLE public.users DROP COLUMN IF EXISTS factchecker;
