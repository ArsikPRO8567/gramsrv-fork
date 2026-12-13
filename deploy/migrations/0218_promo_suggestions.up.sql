-- Раунд 66: suggestions — уведомления вверху чатов (help.getPromoData).
-- Документация: https://corefork.telegram.org/api/config#suggestions.
--
-- help.promoData несёт два вида подсказок, которые официальные клиенты
-- (Android DrKLO: DialogsActivity; Desktop: Data::PromoSuggestions) рисуют
-- баннером над списком чатов:
--   * custom_pending_suggestion (help.pendingSuggestion#e7e82e12) —
--     кастомное уведомление с готовыми title/description/url; на сервере
--     настраивается оператором в админке (вкладка «Рассылки») и показывается
--     всем пользователям;
--   * pending_suggestions (Vector<string>) — базовые подсказки-идентификаторы;
--     для участников peer-to-peer login program публикуется PREMIUM_SMSJOBS —
--     клиент показывает приглашение «Premium за смс» и по клику открывает
--     меню подключения (tg://settings/premium_sms, SMSSubscribeSheet).
--
-- promo_custom_suggestion — строка-синглтон с активным кастомным
-- уведомлением. Каждая публикация (включение/обновление) генерирует новый
-- идентификатор suggestion, поэтому уведомление появляется у всех
-- пользователей заново; выключение сохраняет текст для админки, но баннер не
-- отдаётся.
CREATE TABLE public.promo_custom_suggestion (
    id smallint DEFAULT 1 NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    suggestion character varying(64) DEFAULT ''::character varying NOT NULL,
    title text DEFAULT ''::character varying NOT NULL,
    description text DEFAULT ''::character varying NOT NULL,
    url text DEFAULT ''::character varying NOT NULL,
    updated_at timestamp without time zone DEFAULT now() NOT NULL,
    CONSTRAINT promo_custom_suggestion_pkey PRIMARY KEY (id),
    CONSTRAINT promo_custom_suggestion_singleton CHECK (id = 1)
);

INSERT INTO public.promo_custom_suggestion (id) VALUES (1)
ON CONFLICT (id) DO NOTHING;

-- promo_suggestion_dismissals — закрытия подсказок пользователями
-- (help.dismissSuggestion#f50dbaa1 с peer=inputPeerEmpty). Закрытая
-- подсказка перестаёт попадать в pending_suggestions /
-- custom_pending_suggestion этого пользователя; сам список закрытий
-- возвращается в dismissed_suggestions (нужен клиентам для inverted
-- suggestions, например BIRTHDAY_CONTACTS_TODAY).
CREATE TABLE public.promo_suggestion_dismissals (
    user_id bigint NOT NULL,
    suggestion character varying(64) NOT NULL,
    dismissed_at timestamp without time zone DEFAULT now() NOT NULL,
    CONSTRAINT promo_suggestion_dismissals_pkey PRIMARY KEY (user_id, suggestion),
    CONSTRAINT promo_suggestion_dismissals_suggestion_nonempty CHECK (suggestion <> '')
);

CREATE INDEX promo_suggestion_dismissals_suggestion_idx
    ON public.promo_suggestion_dismissals (suggestion);
