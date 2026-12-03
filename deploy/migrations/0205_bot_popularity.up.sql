-- Раунд 56: популярные боты (bots.getPopularAppBots).
--
-- Два столбца в таблице настроек ботов:
--   monthly_users  — число пользователей бота в месяц (аудитория для сортировки
--                    списка популярных ботов);
--   is_popular_bot — флаг: при активации бот попадает в список популярных
--                    ботов, который клиент запрашивает методом
--                    bots.getPopularAppBots.
--
-- Управление — через админ-панель (действие set-bot-popularity) либо напрямую
-- в базе; дефолты не меняют поведение существующих ботов.

ALTER TABLE public.bots
    ADD COLUMN monthly_users bigint DEFAULT 0 NOT NULL,
    ADD COLUMN is_popular_bot boolean DEFAULT false NOT NULL;
