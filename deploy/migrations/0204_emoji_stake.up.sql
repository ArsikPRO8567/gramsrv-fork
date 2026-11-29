-- Раунд 55: игра «Emoji Stake» (кости со ставками в TON в диалоге с 777000).
-- Состояние игры одного игрока: текущий game_hash раунда (клиент предъявляет
-- его обратно в inputMediaStakeDice), предыдущая ставка, серия побед. Таблица
-- одна строка на игрока — upsert в агрегате EmojiStakeSettle.
CREATE TABLE public.emoji_stake_state (
    user_id bigint PRIMARY KEY,
    game_hash text NOT NULL,
    prev_stake bigint NOT NULL DEFAULT 0,
    current_streak integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT emoji_stake_state_hash_check CHECK (length(game_hash) BETWEEN 1 AND 128),
    CONSTRAINT emoji_stake_state_user_check CHECK (user_id > 0),
    CONSTRAINT emoji_stake_state_stake_check CHECK (prev_stake >= 0),
    CONSTRAINT emoji_stake_state_streak_check CHECK (current_streak >= 0)
);
