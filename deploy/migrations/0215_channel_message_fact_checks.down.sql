-- Откат миграции 0215: удаление таблицы факт-чеков.
DROP TABLE IF EXISTS public.channel_message_fact_checks;
