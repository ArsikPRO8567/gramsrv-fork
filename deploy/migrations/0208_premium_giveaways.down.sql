DROP TABLE IF EXISTS gift_codes;
DROP TABLE IF EXISTS premium_giveaways;
ALTER TABLE stars_transactions DROP COLUMN IF EXISTS giveaway_msg_id;
