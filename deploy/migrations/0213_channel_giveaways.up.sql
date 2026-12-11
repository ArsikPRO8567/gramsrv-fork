-- Раунд 31: полные жизненные циклы розыгрышей (giveaways).
--
-- Официальный запуск розыгрыша публикует ДВЕ публикации в буст-канале:
-- 1) сервисное сообщение messageActionGiveawayLaunch (stars только для
--    звёздных розыгрышей), 2) основное сообщение с media=messageMediaGiveaway
--    (months для Premium-розыгрыша, stars для звёздного). По завершении
--    публикуются результаты: при скрытых победителях — сервисное сообщение
--    messageActionGiveawayResults (только количество победителей и
--    нераспределённых призов), при открытых — сообщение с media=
--    messageMediaGiveawayResults. Победители получают призы: звёзды —
--    messageActionPrizeStars от 777000, Premium — messageActionGiftCode
--    (via_giveaway=true) от 777000.
--
-- До этого раунда существовала только stars_giveaways (финансовая форма
-- звёздных розыгрышей без победителей/результатов). Новая таблица
-- channel_giveaways — единый жизненный цикл для обоих типов; существующие
-- активные кампании stars_giveaways переносятся в неё как kind='stars'.

CREATE TABLE public.channel_giveaways (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	buyer_user_id bigint NOT NULL,
	channel_id bigint NOT NULL,
	kind text NOT NULL,
	months integer NOT NULL DEFAULT 0,
	stars bigint NOT NULL DEFAULT 0,
	per_user_stars bigint NOT NULL DEFAULT 0,
	quantity integer NOT NULL,
	until_date integer NOT NULL,
	only_new_subscribers boolean NOT NULL DEFAULT false,
	winners_visible boolean NOT NULL DEFAULT false,
	prize_description text NOT NULL DEFAULT '',
	additional_peers jsonb NOT NULL DEFAULT '[]'::jsonb,
	countries_iso2 jsonb NOT NULL DEFAULT '[]'::jsonb,
	random_id bigint NOT NULL DEFAULT 0,
	launch_service_message_id integer NOT NULL DEFAULT 0,
	launch_message_id integer NOT NULL DEFAULT 0,
	results_message_id integer NOT NULL DEFAULT 0,
	state text NOT NULL DEFAULT 'active',
	winners jsonb NOT NULL DEFAULT '[]'::jsonb,
	created_at integer NOT NULL,
	completed_at integer NOT NULL DEFAULT 0,
	purpose_json jsonb NOT NULL DEFAULT '{}'::jsonb,
	CONSTRAINT channel_giveaways_shape_check CHECK (
		buyer_user_id > 0 AND channel_id > 0 AND quantity > 0 AND
		until_date > created_at AND created_at > 0 AND
		kind IN ('premium', 'stars') AND
		state IN ('active', 'completed', 'cancelled') AND
		((kind = 'premium' AND months > 0 AND stars = 0 AND per_user_stars = 0) OR
		 (kind = 'stars' AND stars > 0 AND per_user_stars > 0 AND
		  quantity::bigint * per_user_stars = stars AND months = 0)) AND
		jsonb_typeof(additional_peers) = 'array' AND jsonb_typeof(countries_iso2) = 'array' AND
		jsonb_typeof(winners) = 'array')
);

CREATE INDEX channel_giveaways_channel_state_until_idx
	ON public.channel_giveaways(channel_id, state, until_date, id);
-- Обычный (не уникальный) индекс карточки запуска: уникальность обеспечивают
-- (buyer,channel,random_id) и идемпотентность отправки карточки; уникальный
-- арбитр здесь ломал бы конкурентные повторы той же формы (23505 на ON CONFLICT
-- с другим арбитром).
CREATE INDEX channel_giveaways_launch_idx
	ON public.channel_giveaways(channel_id, launch_message_id) WHERE launch_message_id > 0;
CREATE UNIQUE INDEX channel_giveaways_buyer_random_uidx
	ON public.channel_giveaways(buyer_user_id, channel_id, random_id) WHERE random_id <> 0;

-- Предоплаченные розыгрыши (prepaid giveaways): купленные пользователем слоты,
-- отображаются в premium.boostsStatus.prepaid_giveaways и запускаются через
-- payments.launchPrepaidGiveaway. Локальный источник слотов — выдача из админки.
CREATE TABLE public.prepaid_giveaway_credits (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	user_id bigint NOT NULL,
	kind text NOT NULL,
	months integer NOT NULL DEFAULT 0,
	stars bigint NOT NULL DEFAULT 0,
	quantity integer NOT NULL,
	created_at integer NOT NULL,
	used_at integer NOT NULL DEFAULT 0,
	used_by_giveaway_id bigint NOT NULL DEFAULT 0,
	CONSTRAINT prepaid_giveaway_credits_shape_check CHECK (
		user_id > 0 AND quantity > 0 AND created_at > 0 AND kind IN ('premium', 'stars') AND
		((kind = 'premium' AND months > 0 AND stars = 0) OR
		 (kind = 'stars' AND stars > 0 AND months = 0)))
);

CREATE INDEX prepaid_giveaway_credits_user_kind_idx
	ON public.prepaid_giveaway_credits(user_id, kind, used_at, id);

-- Формы оплаты запуска Premium-розыгрышей (inputInvoicePremiumGiftCode с
-- purpose=inputStorePaymentPremiumGiveaway / inputInvoiceStars с той же целью).
CREATE TABLE public.giveaway_launch_forms (
	buyer_user_id bigint NOT NULL,
	form_id bigint NOT NULL,
	months integer NOT NULL,
	quantity integer NOT NULL,
	currency character varying(16) NOT NULL,
	amount bigint NOT NULL,
	purpose_json jsonb NOT NULL,
	issued_at integer NOT NULL,
	expires_at integer NOT NULL,
	PRIMARY KEY (buyer_user_id, form_id),
	CONSTRAINT giveaway_launch_forms_shape_check CHECK (
		buyer_user_id > 0 AND form_id <> 0 AND months > 0 AND quantity > 0 AND
		currency <> '' AND amount > 0 AND issued_at > 0 AND expires_at = issued_at + 600 AND
		jsonb_typeof(purpose_json) = 'object')
);

-- Идемпотентность исполнения формы запуска: одна форма = одна кампания.
CREATE TABLE public.giveaway_launch_commands (
	buyer_user_id bigint NOT NULL,
	form_id bigint NOT NULL,
	request_fingerprint bytea NOT NULL,
	campaign_id bigint NOT NULL,
	created_at integer NOT NULL,
	PRIMARY KEY (buyer_user_id, form_id),
	CONSTRAINT giveaway_launch_commands_fingerprint_check CHECK (octet_length(request_fingerprint) = 32)
);

-- Победители розыгрышей Premium получают entitlement с источником 'giveaway'.
ALTER TABLE public.premium_entitlements DROP CONSTRAINT IF EXISTS premium_entitlements_source_valid;
ALTER TABLE public.premium_entitlements
	ADD CONSTRAINT premium_entitlements_source_valid CHECK (source IN ('purchase', 'gift', 'gift_code', 'admin', 'promo', 'giveaway'));

-- Перенос существующих кампаний stars_giveaways в единый жизненный цикл.
INSERT INTO public.channel_giveaways
	(buyer_user_id, channel_id, kind, months, stars, per_user_stars, quantity, until_date,
	 only_new_subscribers, winners_visible, prize_description, additional_peers, countries_iso2,
	 random_id, launch_message_id, state, created_at, purpose_json)
SELECT s.buyer_user_id, s.channel_id, 'stars', 0, s.stars, s.per_user_stars, s.users, s.until_date,
	COALESCE((s.purpose_json->>'only_new_subscribers')::boolean, false),
	COALESCE((s.purpose_json->>'winners_are_visible')::boolean, false),
	COALESCE(s.purpose_json->>'prize_description', ''),
	COALESCE(s.purpose_json->'additional_peers', '[]'::jsonb),
	COALESCE(s.purpose_json->'countries_iso2', '[]'::jsonb),
	s.random_id, s.launch_message_id, s.state, s.created_at, s.purpose_json
FROM public.stars_giveaways s
WHERE NOT EXISTS (
	SELECT 1 FROM public.channel_giveaways g
	WHERE g.channel_id = s.channel_id AND g.launch_message_id = s.launch_message_id);
