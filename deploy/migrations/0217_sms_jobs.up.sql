-- Раунд 65: состояние участия в peer-to-peer login program (smsjobs).
-- Документация: https://corefork.telegram.org/methods#working-with-sms-jobs.
--
-- user_sms_jobs — счётчик и настройки участника (строка создаётся при
-- smsjobs.join; все параметры счётчика хранятся на участнике):
--   required_sms    — необходимое кол-во смс для заполнения счётчика;
--   counter_sent    — отправленное кол-во смс к текущему счётчику;
--   reward_months   — длительность премиум-подписки в награду (месяцы);
--   counter_since   — с какого момента (unix-сек) копится текущий счётчик;
--   recent_sent / recent_since — скользящее дневное окно лимита
--                     (smsjobs.status.recent_sent/recent_since/recent_remains);
--   last_gift_slug  — слаг гифткода последней награды
--                     (smsjobs.status.last_gift_slug, flags.1);
--   reward_claimed  — награда за текущее заполнение выдаётся/выдана
--                     (однопобедная метка выдачи, сбрасывается при сбросе
--                     счётчика).
CREATE TABLE public.user_sms_jobs (
    user_id bigint NOT NULL,
    joined boolean DEFAULT false NOT NULL,
    allow_international boolean DEFAULT false NOT NULL,
    required_sms integer DEFAULT 10 NOT NULL,
    counter_sent integer DEFAULT 0 NOT NULL,
    reward_months integer DEFAULT 3 NOT NULL,
    counter_since integer DEFAULT 0 NOT NULL,
    recent_sent integer DEFAULT 0 NOT NULL,
    recent_since integer DEFAULT 0 NOT NULL,
    last_gift_slug character varying(64) DEFAULT ''::character varying NOT NULL,
    reward_claimed boolean DEFAULT false NOT NULL,
    updated_at timestamp without time zone DEFAULT now() NOT NULL,
    CONSTRAINT user_sms_jobs_pkey PRIMARY KEY (user_id),
    CONSTRAINT user_sms_jobs_required_check CHECK (required_sms > 0),
    CONSTRAINT user_sms_jobs_reward_check CHECK (reward_months > 0),
    CONSTRAINT user_sms_jobs_counter_check CHECK (counter_sent >= 0)
);

-- sms_jobs — задания на отправку кода подтверждения участником программы
-- (smsJob#e6a1eeb8 job_id phone_number text). Задание создаётся, когда код
-- подтверждения доставляется на телефон (auth.sendCode): участник с номера
-- своего телефона отправляет смс получателю и завершает задание
-- (smsjobs.finishJob); завершённое без ошибки задание увеличивает счётчик
-- на 1, задание с ошибкой (flags.0 error) помечается failed.
CREATE TABLE public.sms_jobs (
    job_id character varying(64) NOT NULL,
    user_id bigint NOT NULL,
    phone_number character varying(32) DEFAULT ''::character varying NOT NULL,
    text text DEFAULT ''::character varying NOT NULL,
    status character varying(16) DEFAULT 'pending'::character varying NOT NULL,
    error text DEFAULT ''::character varying NOT NULL,
    created_at integer DEFAULT 0 NOT NULL,
    finished_at integer DEFAULT 0 NOT NULL,
    CONSTRAINT sms_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT sms_jobs_status_check CHECK (status IN ('pending', 'finished', 'failed'))
);
CREATE INDEX sms_jobs_user_created_idx ON public.sms_jobs (user_id, created_at);
