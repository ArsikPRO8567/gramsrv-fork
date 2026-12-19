-- Раунд 71: восстанавливающий tombstone удалённого аккаунта проходит
-- users_deletion_state_check.
--
-- Миграции 0107/0114 требовали от удалённой строки users полного стирания
-- профиля (имя, фамилия, юзернейм, телефон, about, Premium, emoji-статус).
-- Раунд 70 перевёл удаление по истечении заморозки и ручное удаление из
-- панели (источники freeze_expiry и admin_delete) на «восстанавливающий»
-- tombstone: профиль остаётся в строке users, чтобы панель могла вернуть
-- аккаунт (account.restore). UPDATE такого tombstone нарушал старый
-- CHECK-констрейнт — SQLSTATE 23514 users_deletion_state_check, ни панель,
-- ни автоудаление воркером не могли удалить аккаунт.
--
-- Констрейнт получает третью ветку — «восстанавливающий tombstone»:
--   * источник строго freeze_expiry или admin_delete (полное стирание для
--     этих источников не выполняется никогда);
--   * метки сняты (verified/support=false), последний визит обнулён,
--     цвета, день рождения и личный канал стёрты — как и раньше;
--   * номер и юзернейм могут остаться в строке только под своими флагами
--     блокировки (phone_number_banned / username_banned): без флага они
--     стираются и освобождаются;
--   * сохраняемые для восстановления имя, фамилия, описание, статус
--     Premium, emoji-статус и country_code ограничений не имеют —
--     клиенту они не отдаются (проекция отдаёт «Deleted Account»),
--     восстановление возвращает их владельцу.
--
-- Ветки «живая строка» и «полностью стёртый tombstone» дословно совпадают
-- с миграцией 0114: исторические строки валидны и после апгрейда.

ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_deletion_state_check;
ALTER TABLE public.users
  ADD CONSTRAINT users_deletion_state_check CHECK (
    (deleted_at IS NULL AND deletion_source = '' AND deletion_reason = '')
    OR
    (deleted_at IS NOT NULL
      AND deletion_source IN (
        'manual', 'forgot_password', 'tos_decline', 'password_reset_expiry',
        'account_ttl', 'freeze_expiry'
      )
      AND account_delete_at IS NULL
      AND phone = '' AND first_name = '' AND last_name = '' AND username = ''
      AND country_code = '' AND about = '' AND verified = false AND support = false
      AND premium_expires_at IS NULL
      AND emoji_status_document_id = 0 AND emoji_status_until = 0
      AND emoji_status_collectible_id IS NULL
      AND emoji_status_collectible = '{}'::jsonb
      AND color_set = false AND color = 0 AND color_background_emoji_id = 0
      AND profile_color_set = false AND profile_color = 0
      AND profile_color_background_emoji_id = 0
      AND birthday_day = 0 AND birthday_month = 0 AND birthday_year = 0
      AND personal_channel_id = 0 AND last_seen_at = 0
      AND octet_length(deletion_reason) <= 1024)
    OR
    (deleted_at IS NOT NULL
      AND deletion_source IN ('freeze_expiry', 'admin_delete')
      AND account_delete_at IS NULL
      AND verified = false AND support = false AND last_seen_at = 0
      AND color_set = false AND color = 0 AND color_background_emoji_id = 0
      AND profile_color_set = false AND profile_color = 0
      AND profile_color_background_emoji_id = 0
      AND birthday_day = 0 AND birthday_month = 0 AND birthday_year = 0
      AND personal_channel_id = 0
      AND (phone_number_banned OR phone = '')
      AND (username_banned OR username = '')
      AND octet_length(deletion_reason) <= 1024)
  );
