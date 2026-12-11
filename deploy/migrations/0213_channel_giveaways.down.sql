-- Откат раунда 31 (жизненные циклы розыгрышей): удаляются таблицы кампаний,
-- предоплаченных слотов и форм запуска; перенос stars_giveaways ->
-- channel_giveaways теряется (проведённые кампании не восстанавливаются в
-- старую финансовую форму — stars_giveaways остаётся без изменений).
DROP TABLE IF EXISTS public.giveaway_launch_commands;
DROP TABLE IF EXISTS public.giveaway_launch_forms;
DROP TABLE IF EXISTS public.prepaid_giveaway_credits;
DROP TABLE IF EXISTS public.channel_giveaways;

ALTER TABLE public.premium_entitlements DROP CONSTRAINT IF EXISTS premium_entitlements_source_valid;
ALTER TABLE public.premium_entitlements
	ADD CONSTRAINT premium_entitlements_source_valid CHECK (source IN ('purchase', 'gift', 'gift_code', 'admin', 'promo'));
