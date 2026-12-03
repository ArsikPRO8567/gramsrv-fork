// Раунд 56: блоки оплаты во вкладке «Звёзды и Premium».
// 1) Рабочие реквизиты банковских карт — список карт, которые сервер принимает
//    для оплат (нативный ввод в клиенте). Добавление/удаление через команды
//    payments.card.upsert / payments.card.delete.
// 2) Варианты покупки звёзд — настраиваемое количество и цена для topup/gift/
//    giveaway (stars.option.upsert / stars.option.delete).

import {
  CreditCard,
  Plus,
  Trash2
} from "lucide-react";
import { useState } from "react";
import { ActionButton } from "../components/ActionButton";
import { Badge } from "../components/ui";
import { useI18n } from "../i18n";
import type { PaymentCard, StarsPurchaseOption } from "../types";

function maskedCard(number: string): string {
  const digits = number.replace(/\D/g, "");
  if (digits.length <= 8) {
    return digits || "—";
  }
  return `${digits.slice(0, 4)}…${digits.slice(-4)}`;
}

function newCard(): PaymentCard {
  return {
    id: 0,
    label: "",
    card_number: "",
    expiry_month: 0,
    expiry_year: 0,
    cvc: "",
    enabled: true,
    created_at: 0,
    updated_at: 0
  };
}

function validCard(card: PaymentCard): boolean {
  const digits = card.card_number.replace(/\D/g, "");
  return digits.length >= 12 && digits.length <= 19 &&
    card.expiry_month >= 0 && card.expiry_month <= 12 &&
    card.expiry_year >= 0 && card.expiry_year <= 2100;
}

function cardPayload(card: PaymentCard) {
  return {
    id: card.id,
    label: card.label.trim(),
    card_number: card.card_number.replace(/\D/g, ""),
    expiry_month: card.expiry_month,
    expiry_year: card.expiry_year,
    cvc: (card.cvc ?? "").trim(),
    enabled: card.enabled
  };
}

function newOption(kind: StarsPurchaseOption["kind"]): StarsPurchaseOption {
  return {
    kind,
    stars: 1000,
    currency: "USD",
    amount: 99,
    yearly_boosts: kind === "giveaway" ? 4 : 0,
    winners: kind === "giveaway"
      ? [{ users: 1, per_user_stars: 1000 }]
      : [],
    enabled: true,
    sort_order: 100,
    version: 0
  };
}

function validOption(option: StarsPurchaseOption): boolean {
  if (!(option.stars > 0) || !(option.amount > 0) || !/^[A-Z]{3}$/.test(option.currency)) {
    return false;
  }
  if (option.kind === "giveaway") {
    return (option.winners ?? []).every((winner) =>
      winner.users > 0 && winner.per_user_stars > 0 &&
      winner.users * winner.per_user_stars === option.stars);
  }
  return true;
}

function optionPayload(option: StarsPurchaseOption) {
  return {
    kind: option.kind,
    stars: option.stars,
    currency: option.currency.trim().toUpperCase(),
    amount: option.amount,
    yearly_boosts: option.yearly_boosts ?? 0,
    winners: (option.winners ?? []).map((winner) => ({
      users: winner.users, per_user_stars: winner.per_user_stars
    })),
    enabled: option.enabled,
    sort_order: option.sort_order,
    expected_version: option.version
  };
}

const OPTION_KINDS: StarsPurchaseOption["kind"][] = ["topup", "gift", "giveaway"];

export function PaymentCardsBlock({ cards, onReload }: {
  cards: PaymentCard[];
  onReload: () => void;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<PaymentCard>(newCard());

  return (
    <section className="surface premium-catalog-compact">
      <div className="section-head-row">
        <h2><CreditCard size={16} /> {t("payment.cardsTitle")}</h2>
        <p className="section-hint">{t("payment.cardsHint")}</p>
      </div>
      <div className="premium-plan-list">
        {cards.map((card) => (
          <details className="premium-plan-card" key={card.id}>
            <summary>
              <span className="premium-plan-identity">
                <strong>{card.label || maskedCard(card.card_number)}</strong>
                <span>{maskedCard(card.card_number)}</span>
              </span>
              <span className="premium-plan-summary-value">
                <small>{t("payment.expiry")}</small>
                <strong>{card.expiry_month > 0 ? `${String(card.expiry_month).padStart(2, "0")}/${card.expiry_year}` : "—"}</strong>
              </span>
              <Badge tone={card.enabled ? "good" : "neutral"}>
                {card.enabled ? t("common.enabled") : t("common.disabled")}
              </Badge>
              <ActionButton compact tone="danger" icon={<Trash2 size={13} />} label={t("payment.delete")}
                path="/api/actions/payment-card-delete"
                payload={() => ({ id: card.id })} onDone={onReload} />
            </summary>
          </details>
        ))}
        <details className="premium-plan-card" open={!cards.length}>
          <summary>
            <span className="premium-plan-identity">
              <strong><Plus size={14} /> {t("payment.addCard")}</strong>
            </span>
          </summary>
          <div className="premium-plan-editor">
            <div className="premium-plan-field-grid">
              <label className="premium-plan-field"><span>{t("payment.label")}</span>
                <input value={draft.label} onChange={(event) => setDraft({ ...draft, label: event.target.value })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.cardNumber")}</span>
                <input inputMode="numeric" value={draft.card_number} placeholder="4111 1111 1111 1111"
                  onChange={(event) => setDraft({ ...draft, card_number: event.target.value })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.expiryMonth")}</span>
                <input type="number" min={0} max={12} value={draft.expiry_month}
                  onChange={(event) => setDraft({ ...draft, expiry_month: Number(event.target.value) })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.expiryYear")}</span>
                <input type="number" min={0} max={2100} value={draft.expiry_year}
                  onChange={(event) => setDraft({ ...draft, expiry_year: Number(event.target.value) })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.cvc")}</span>
                <input value={draft.cvc ?? ""} onChange={(event) => setDraft({ ...draft, cvc: event.target.value })} />
              </label>
              <label className="gift-switch">
                <input type="checkbox" checked={draft.enabled}
                  onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />
                <span className="gift-switch-track"><span /></span>
                {draft.enabled ? t("common.enabled") : t("common.disabled")}
              </label>
            </div>
            <footer className="premium-plan-footer">
              <ActionButton compact tone="neutral" icon={<Plus size={13} />} label={t("payment.save")}
                path="/api/actions/payment-card-upsert"
                disabled={!validCard(draft)}
                payload={() => cardPayload(draft)}
                onDone={() => { setDraft(newCard()); onReload(); }} />
            </footer>
          </div>
        </details>
      </div>
    </section>
  );
}

export function StarsOptionsBlock({ options, onReload }: {
  options: StarsPurchaseOption[];
  onReload: () => void;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<StarsPurchaseOption>(newOption("topup"));
  const [draftKind, setDraftKind] = useState<StarsPurchaseOption["kind"]>("topup");

  return (
    <section className="surface premium-catalog-compact">
      <div className="section-head-row">
        <h2>{t("payment.optionsTitle")}</h2>
        <p className="section-hint">{t("payment.optionsHint")}</p>
      </div>
      <div className="premium-plan-list">
        {options.map((option) => (
          <details className="premium-plan-card" key={`${option.kind}:${option.stars}:${option.currency}`}>
            <summary>
              <span className="premium-plan-identity">
                <strong>★ {option.stars}</strong>
                <span>{t(`starsOptions.kind_${option.kind}`)}</span>
              </span>
              <span className="premium-plan-summary-value">
                <small>{t("payment.price")}</small>
                <strong>{option.currency} {option.amount}</strong>
              </span>
              {(option.winners ?? []).length > 0 && (
                <span className="premium-plan-summary-value">
                  <small>{t("payment.winnersCount")}</small>
                  <strong>{(option.winners ?? []).map((winner) => winner.users).join(", ")}</strong>
                </span>
              )}
              <Badge tone={option.enabled ? "good" : "neutral"}>
                {option.enabled ? t("common.enabled") : t("common.disabled")}
              </Badge>
              <ActionButton compact tone="danger" icon={<Trash2 size={13} />} label={t("payment.delete")}
                path="/api/actions/stars-option-delete"
                payload={() => ({ kind: option.kind, stars: option.stars, currency: option.currency })}
                onDone={onReload} />
            </summary>
          </details>
        ))}
        <details className="premium-plan-card" open={!options.length}>
          <summary>
            <span className="premium-plan-identity">
              <strong><Plus size={14} /> {t("payment.addOption")}</strong>
            </span>
          </summary>
          <div className="premium-plan-editor">
            <div className="premium-plan-field-grid">
              <label className="premium-plan-field"><span>{t("payment.kind")}</span>
                <select value={draftKind}
                  onChange={(event) => {
                    const kind = event.target.value as StarsPurchaseOption["kind"];
                    setDraftKind(kind);
                    setDraft(newOption(kind));
                  }}>
                  {OPTION_KINDS.map((kind) => (
                    <option key={kind} value={kind}>{t(`starsOptions.kind_${kind}`)}</option>
                  ))}
                </select>
              </label>
              <label className="premium-plan-field"><span>{t("payment.stars")}</span>
                <input type="number" min={1} value={draft.stars}
                  onChange={(event) => setDraft({ ...draft, stars: Number(event.target.value) })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.currency")}</span>
                <input maxLength={3} value={draft.currency}
                  onChange={(event) => setDraft({ ...draft, currency: event.target.value.toUpperCase() })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.price")}</span>
                <input type="number" min={1} value={draft.amount}
                  onChange={(event) => setDraft({ ...draft, amount: Number(event.target.value) })} />
              </label>
              {draftKind === "giveaway" && (
                <label className="premium-plan-field"><span>{t("payment.yearlyBoosts")}</span>
                  <input type="number" min={0} max={100} value={draft.yearly_boosts ?? 0}
                    onChange={(event) => setDraft({ ...draft, yearly_boosts: Number(event.target.value) })} />
                </label>
              )}
              {draftKind === "giveaway" && (draft.winners ?? []).map((winner, index) => (
                <div className="premium-plan-field" key={index}>
                  <span>{t("payment.winnerSplit", { index: index + 1 })}</span>
                  <div className="premium-input-affix">
                    <input type="number" min={1} value={winner.users} aria-label={t("payment.winnerUsers")}
                      onChange={(event) => {
                        const next = [...(draft.winners ?? [])];
                        next[index] = { ...winner, users: Number(event.target.value) };
                        setDraft({ ...draft, winners: next });
                      }} />
                    <input type="number" min={1} value={winner.per_user_stars} aria-label={t("payment.winnerStars")}
                      onChange={(event) => {
                        const next = [...(draft.winners ?? [])];
                        next[index] = { ...winner, per_user_stars: Number(event.target.value) };
                        setDraft({ ...draft, winners: next });
                      }} />
                  </div>
                </div>
              ))}
              {draftKind === "giveaway" && (
                <button className="btn icon-text" type="button"
                  onClick={() => setDraft({ ...draft, winners: [...(draft.winners ?? []), { users: 1, per_user_stars: draft.stars }] })}>
                  <Plus size={13} /> {t("payment.addWinnerSplit")}
                </button>
              )}
              <label className="premium-plan-field"><span>{t("premium.sortOrder")}</span>
                <input type="number" value={draft.sort_order}
                  onChange={(event) => setDraft({ ...draft, sort_order: Number(event.target.value) })} />
              </label>
              <label className="gift-switch">
                <input type="checkbox" checked={draft.enabled}
                  onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />
                <span className="gift-switch-track"><span /></span>
                {draft.enabled ? t("common.enabled") : t("common.disabled")}
              </label>
            </div>
            <footer className="premium-plan-footer">
              <ActionButton compact tone="neutral" icon={<Plus size={13} />} label={t("payment.save")}
                path="/api/actions/stars-option-upsert"
                disabled={!validOption(draft)}
                payload={() => optionPayload(draft)}
                onDone={() => { setDraft(newOption(draftKind)); onReload(); }} />
            </footer>
          </div>
        </details>
      </div>
    </section>
  );
}
