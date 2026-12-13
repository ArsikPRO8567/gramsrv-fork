-- Откат 0218_promo_suggestions: обе таблицы созданы раундом 66 с нуля и
-- содержат только баннеры/закрытия, поэтому удаление безопасно.

DROP INDEX IF EXISTS public.promo_suggestion_dismissals_suggestion_idx;
DROP TABLE IF EXISTS public.promo_suggestion_dismissals;
DROP TABLE IF EXISTS public.promo_custom_suggestion;
