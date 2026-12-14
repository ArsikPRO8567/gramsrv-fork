-- Раунд 68: расширенные параметры заморозки аккаунта.
--
-- Официальный сервер при заморозке помечает аккаунт «удалённым» (другие
-- пользователи видят «Deleted Account»), а значок заморозки — кастомная
-- верификация от имени 777000. Механика заморозки в коде сервера была
-- реализована наполовину (account_restrictions, миграции 0088/0131): заморозка
-- и апелляция были, но не было операторских настроек поведения заморозки.
--
-- Новые колонки:
--   1) users.phone_number_banned — блокировка входа по номеру телефона
--      (auth.sendCode/auth.signIn отвечают PHONE_NUMBER_BANNED). Выдаётся
--      при заморозке с настройкой «заблокировать логин», снимается при
--      разморозке — возможность войти в аккаунт возвращается вместе с
--      остальными данными. Флаг живёт в users (а не в account_restrictions),
--      потому что влияет на независимую от заморозки поверхность входа.
--   2) account_restrictions.reset_sessions — «сбросить все сессии при
--      заморозке» (да/нет). При заморозке с включённой настройкой все
--      авторизации аккаунта terminating'ся; при разморозке сессии не
--      восстанавливаются — пользователь входит заново.
--   3) account_restrictions.block_phone_login — снимок настройки «заблокировать
--      ли номер телефона для входа» на момент заморозки (связана с
--      users.phone_number_banned, но хранится рядом с остальными параметрами
--      заморозки, чтобы панель показывала, что было выбрано при заморозке).
--   4) account_restrictions.show_badge — «отображать ли значок заморозки».
--      Значок — кастомная верификация от 777000 (bot_verification_icon);
--      при false аккаунт для всех выглядит как «Deleted Account» без значка.
--
-- Колонки аддитивные с дефолтами: существующие заморозки (миграции 0088/0131)
-- сохраняют поведение, а show_badge=true означает, что уже замороженные
-- аккаунты получают официальный вид со значком. Констрейнт формы
-- account_restrictions_freeze_shape_check (0088) не затрагивается: он
-- описывает только since/until/appeal_url, новые параметры независимы.

ALTER TABLE public.users
    ADD COLUMN IF NOT EXISTS phone_number_banned boolean NOT NULL DEFAULT false;

ALTER TABLE public.account_restrictions
    ADD COLUMN IF NOT EXISTS reset_sessions boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS block_phone_login boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS show_badge boolean NOT NULL DEFAULT true;

