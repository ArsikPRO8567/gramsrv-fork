-- Раунд 54: административная выдача Stars/TON с опциональным комментарием
-- транзакции. Комментарий хранится в description (проекция в
-- starsTransaction.description), title остаётся пустым — клиент локализует
-- строку истории по peer-конструктору. Леджеры ton/channel_* не имели
-- текстовых колонок: у user-леджера stars_transactions они есть с 0090.
ALTER TABLE public.ton_transactions
    ADD COLUMN IF NOT EXISTS title text DEFAULT '' NOT NULL,
    ADD COLUMN IF NOT EXISTS description text DEFAULT '' NOT NULL;
ALTER TABLE public.channel_stars_transactions
    ADD COLUMN IF NOT EXISTS title text DEFAULT '' NOT NULL,
    ADD COLUMN IF NOT EXISTS description text DEFAULT '' NOT NULL;
ALTER TABLE public.channel_ton_transactions
    ADD COLUMN IF NOT EXISTS title text DEFAULT '' NOT NULL,
    ADD COLUMN IF NOT EXISTS description text DEFAULT '' NOT NULL;
