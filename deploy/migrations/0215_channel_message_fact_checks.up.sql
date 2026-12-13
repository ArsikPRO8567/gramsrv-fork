-- Раунд 64: факт-чеки постов каналов (factCheck#b89bfccf).
--
-- Хранит пояснительный текст факт-чекеров для постов каналов:
-- https://corefork.telegram.org/methods#working-with-fact-checks.
-- Управление (messages.editFactCheck / messages.deleteFactCheck) доступно
-- только аккаунтам с флагом factchecker (ботам — плюс service_account);
-- чтение (messages.getFactCheck и проекция message.factcheck) — всем.
--
-- Каждый факт-чек привязан к посту канала (channel_messages). Строка
-- удаляется при снятии факт-чека (messages.deleteFactCheck) — пустой
-- факт-чек не хранится. Hash для клиентского кэша вычисляется из
-- содержимого на лету (см. domain.FactCheckHash), отдельно не хранится.
CREATE TABLE public.channel_message_fact_checks (
    channel_id bigint NOT NULL,
    message_id integer NOT NULL,
    -- Двухбуквенный код страны (factCheck.country, flags.1); сервер
    -- editFactCheck страну не принимает — колонка зарезервирована под
    -- будущие расширения и заполняется пустой строкой.
    country character varying(8) DEFAULT ''::character varying NOT NULL,
    text text DEFAULT ''::character varying NOT NULL,
    entities jsonb DEFAULT '[]'::jsonb NOT NULL,
    -- Кто последний выставил факт-чек (users.id) и когда (unix-сек).
    updated_by bigint DEFAULT 0 NOT NULL,
    updated_at integer DEFAULT 0 NOT NULL,
    CONSTRAINT channel_message_fact_checks_pkey PRIMARY KEY (channel_id, message_id),
    CONSTRAINT channel_message_fact_checks_text_check CHECK (text <> ''::text)
);
