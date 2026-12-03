-- Раунд 56: настраиваемые в админке варианты покупки звёзд (количество и цена).
-- kind = topup   — покупки звёзд себе (payments.getStarsTopupOptions);
-- kind = gift    — подарки звёзд другу (payments.getStarsGiftOptions);
-- kind = giveaway— розыгрыши звёзд (payments.getStarsGiveawayOptions).
-- winners_json — список вариантов победителей [{users, per_user_stars}] для giveaway.
-- До применения опций в админке таблица пуста: RPC отдаёт встроенные значения
-- по умолчанию (fallback в internal/rpc/payments_star_gifts.go).

CREATE TABLE stars_purchase_options (
    kind text NOT NULL,
    stars bigint NOT NULL,
    currency text NOT NULL DEFAULT 'USD',
    amount bigint NOT NULL,
    yearly_boosts int NOT NULL DEFAULT 0,
    winners_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    enabled boolean NOT NULL DEFAULT true,
    sort_order int NOT NULL DEFAULT 0,
    version bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, stars, currency),
    CONSTRAINT stars_purchase_options_kind_valid
        CHECK (kind IN ('topup', 'gift', 'giveaway')),
    CONSTRAINT stars_purchase_options_stars_valid CHECK (stars > 0),
    CONSTRAINT stars_purchase_options_amount_valid CHECK (amount > 0)
);
