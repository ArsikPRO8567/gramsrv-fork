-- Откат 0209: возврат shape-констрейнтов к состоянию 0195 (без
-- 'premium_giveaway'). Строки с kind='premium_giveaway' на момент отката
-- должны отсутствовать — иначе констрейнт не примется; это соответствует
-- down-семантике 0208 (таблицы розыгрышей удаляются раньше).

ALTER TABLE public.stars_purchase_forms
    DROP CONSTRAINT IF EXISTS stars_purchase_forms_shape_check;
ALTER TABLE public.stars_purchase_forms
    ADD CONSTRAINT stars_purchase_forms_shape_check CHECK (
        kind IN ('topup', 'gift', 'giveaway') AND buyer_user_id > 0 AND form_id <> 0 AND
        ((kind IN ('topup', 'giveaway') AND recipient_user_id IS NULL) OR
         (kind = 'gift' AND recipient_user_id > 0 AND buyer_user_id <> recipient_user_id)) AND
        ((spend_peer_type IS NULL AND spend_peer_id IS NULL) OR
         (kind = 'topup' AND spend_peer_type IN ('user', 'channel') AND spend_peer_id > 0)) AND
        ((kind = 'topup' AND jsonb_typeof(purpose_json) = 'object' AND
          (purpose_json = '{}'::jsonb OR
           (purpose_json ? 'acquisition' AND jsonb_typeof(purpose_json->'acquisition') = 'string' AND
            purpose_json->>'acquisition' IN ('appstore', 'playmarket', 'bot')))) OR
         (kind = 'gift' AND purpose_json = '{}'::jsonb) OR
         (kind = 'giveaway' AND jsonb_typeof(purpose_json) = 'object' AND purpose_json <> '{}'::jsonb)) AND
        stars > 0 AND amount > 0 AND char_length(currency) = 3 AND
        currency = upper(currency) AND issued_at > 0 AND
        expires_at = issued_at + 600);

ALTER TABLE public.stars_purchase_commands
    DROP CONSTRAINT IF EXISTS stars_purchase_commands_shape_check;
ALTER TABLE public.stars_purchase_commands
    ADD CONSTRAINT stars_purchase_commands_shape_check CHECK (
        kind IN ('topup', 'gift', 'giveaway') AND buyer_user_id > 0 AND form_id <> 0 AND
        ((kind IN ('topup', 'giveaway') AND recipient_user_id IS NULL) OR
         (kind = 'gift' AND recipient_user_id > 0 AND buyer_user_id <> recipient_user_id)) AND
        ((spend_peer_type IS NULL AND spend_peer_id IS NULL) OR
         (kind = 'topup' AND spend_peer_type IN ('user', 'channel') AND spend_peer_id > 0)) AND
        ((kind = 'topup' AND jsonb_typeof(purpose_json) = 'object' AND
          (purpose_json = '{}'::jsonb OR
           (purpose_json ? 'acquisition' AND jsonb_typeof(purpose_json->'acquisition') = 'string' AND
            purpose_json->>'acquisition' IN ('appstore', 'playmarket', 'bot')))) OR
         (kind = 'gift' AND purpose_json = '{}'::jsonb) OR
         (kind = 'giveaway' AND jsonb_typeof(purpose_json) = 'object' AND purpose_json <> '{}'::jsonb)) AND
        octet_length(request_fingerprint) = 32 AND stars > 0 AND amount > 0 AND
        char_length(currency) = 3 AND balance_after >= 0 AND
        transaction_id <> '' AND created_at > 0);
