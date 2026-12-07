-- Раунд 59: розыгрыш Premium (kind='premium_giveaway') проходит выпуск формы
-- оплаты и settlement. Миграция 0208 создала таблицы premium_giveaways /
-- gift_codes, но не расширила shape-констрейнты stars_purchase_forms и
-- stars_purchase_commands: INSERT с kind='premium_giveaway' нарушал
-- stars_purchase_forms_shape_check (SQLSTATE 23514) — клиент получал
-- INTERNAL_SERVER_ERROR на payments.getPaymentForm для розыгрыша Premium
-- (лог 2026-12-07T08:06:05: handler_db_queries=3, handler_db_errors=1).
--
-- Правила для нового kind — те же, что у 'giveaway': получателя нет
-- (recipient_user_id IS NULL), purpose_json — непустой объект.
-- Констрейнты пересоздаются идемпотентно: на базах, где пользователь уже
-- правил check вручную, повторное применение не падает.

ALTER TABLE public.stars_purchase_forms
    DROP CONSTRAINT IF EXISTS stars_purchase_forms_shape_check;
ALTER TABLE public.stars_purchase_forms
    ADD CONSTRAINT stars_purchase_forms_shape_check CHECK (
        kind IN ('topup', 'gift', 'giveaway', 'premium_giveaway') AND
        buyer_user_id > 0 AND form_id <> 0 AND
        ((kind IN ('topup', 'giveaway', 'premium_giveaway') AND recipient_user_id IS NULL) OR
         (kind = 'gift' AND recipient_user_id > 0 AND buyer_user_id <> recipient_user_id)) AND
        ((spend_peer_type IS NULL AND spend_peer_id IS NULL) OR
         (kind = 'topup' AND spend_peer_type IN ('user', 'channel') AND spend_peer_id > 0)) AND
        ((kind = 'topup' AND jsonb_typeof(purpose_json) = 'object' AND
          (purpose_json = '{}'::jsonb OR
           (purpose_json ? 'acquisition' AND jsonb_typeof(purpose_json->'acquisition') = 'string' AND
            purpose_json->>'acquisition' IN ('appstore', 'playmarket', 'bot')))) OR
         (kind = 'gift' AND purpose_json = '{}'::jsonb) OR
         (kind IN ('giveaway', 'premium_giveaway') AND jsonb_typeof(purpose_json) = 'object' AND
          purpose_json <> '{}'::jsonb)) AND
        stars > 0 AND amount > 0 AND char_length(currency) = 3 AND
        currency = upper(currency) AND issued_at > 0 AND
        expires_at = issued_at + 600);

ALTER TABLE public.stars_purchase_commands
    DROP CONSTRAINT IF EXISTS stars_purchase_commands_shape_check;
ALTER TABLE public.stars_purchase_commands
    ADD CONSTRAINT stars_purchase_commands_shape_check CHECK (
        kind IN ('topup', 'gift', 'giveaway', 'premium_giveaway') AND
        buyer_user_id > 0 AND form_id <> 0 AND
        ((kind IN ('topup', 'giveaway', 'premium_giveaway') AND recipient_user_id IS NULL) OR
         (kind = 'gift' AND recipient_user_id > 0 AND buyer_user_id <> recipient_user_id)) AND
        ((spend_peer_type IS NULL AND spend_peer_id IS NULL) OR
         (kind = 'topup' AND spend_peer_type IN ('user', 'channel') AND spend_peer_id > 0)) AND
        ((kind = 'topup' AND jsonb_typeof(purpose_json) = 'object' AND
          (purpose_json = '{}'::jsonb OR
           (purpose_json ? 'acquisition' AND jsonb_typeof(purpose_json->'acquisition') = 'string' AND
            purpose_json->>'acquisition' IN ('appstore', 'playmarket', 'bot')))) OR
         (kind = 'gift' AND purpose_json = '{}'::jsonb) OR
         (kind IN ('giveaway', 'premium_giveaway') AND jsonb_typeof(purpose_json) = 'object' AND
          purpose_json <> '{}'::jsonb)) AND
        octet_length(request_fingerprint) = 32 AND stars > 0 AND amount > 0 AND
        char_length(currency) = 3 AND balance_after >= 0 AND
        transaction_id <> '' AND created_at > 0);
