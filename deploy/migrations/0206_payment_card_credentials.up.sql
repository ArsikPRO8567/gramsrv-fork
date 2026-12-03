-- Раунд 56: рабочие реквизиты банковских карт для оплат и сохранённые
-- реквизиты пользователей (нативный ввод карты клиентом без веб-страницы).
--
-- Оплата звёзд / Premium / розыгрышей принимается ТОЛЬКО картой из
-- payment_card_credentials (номер совпадает с активной записью).
-- saved_payment_credentials хранит реквизиты, сохранённые пользователем
-- в аккаунт через inputPaymentCredentials(save=true); при оплате сохранённой
-- картой номер проверяется по той же таблице рабочих реквизитов.

CREATE TABLE payment_card_credentials (
    id bigserial PRIMARY KEY,
    label text NOT NULL DEFAULT '',
    -- Нормализованный номер карты (только цифры); уникален.
    card_number text NOT NULL,
    -- Срок действия: 0 = не проверять.
    expiry_month int NOT NULL DEFAULT 0,
    expiry_year int NOT NULL DEFAULT 0,
    -- CVC/CVV: пусто = не проверять.
    cvc text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX payment_card_credentials_number_key
    ON payment_card_credentials (card_number);

CREATE TABLE saved_payment_credentials (
    user_id bigint NOT NULL,
    credential_id text NOT NULL,
    title text NOT NULL DEFAULT '',
    card_number text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, credential_id)
);

CREATE INDEX saved_payment_credentials_user_idx
    ON saved_payment_credentials (user_id, created_at);
