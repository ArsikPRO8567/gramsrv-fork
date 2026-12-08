// Раунды 56/59: блоки оплаты во вкладке «Звёзды и Premium».
// 1) Рабочие реквизиты банковских карт — список карт, которые сервер принимает
//    для оплат (нативный ввод в клиенте). Добавление/удаление через команды
//    payments.card.upsert / payments.card.delete.
// 2) Варианты покупки звёзд — настраиваемое количество и цена для topup/gift/
//    giveaway (stars.option.upsert / stars.option.delete).
//    Раунд 59: цена вводится обычной суммой (целой или дробной, с точкой) и
//    переводится в минорные единицы по знакам валюты; числовые поля можно
//    полностью стереть и ввести своё значение; у делёжек победителей есть
//    удаление и валидация «победители × звёзды = звёзды в варианте».

import {
  ChevronDown,
  CreditCard,
  Plus,
  Save,
  Settings2,
  Trash2
} from "lucide-react";
import { useState } from "react";
import { ActionButton } from "../components/ActionButton";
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

// ---- раунд 59: цена как обычная сумма ----

// Знаки после запятой у валюты (маленькая таблица: ничего экзотического в
// настройках оплаты не ожидается; всё прочее — 2, как USD/EUR/RUB).
function currencyFractionDigits(currency: string): number {
  switch (currency.toUpperCase()) {
    case "JPY": case "KRW": case "VND": case "CLP": case "ISK":
    case "HUF": case "TWD": case "COP": case "PYG": case "XAF":
    case "XOF": case "RSD": case "UGX": case "NGN":
      return 0;
    case "BHD": case "JOD": case "KWD": case "OMR": case "TND":
    case "IQD": case "LYD":
      return 3;
    default:
      return 2;
  }
}

// parseMajorAmount("9.99") → 999 минорных единиц; "" → NaN (поле стёрто).
function parseMajorAmount(raw: string, digits: number): number {
  const text = raw.trim().replace(",", ".");
  if (!/^\d+(\.\d+)?$/.test(text)) {
    return Number.NaN;
  }
  const scale = Math.pow(10, digits);
  return Math.round(parseFloat(text) * scale);
}

function formatMajorAmount(minor: number, digits: number): string {
  return (minor / Math.pow(10, digits)).toFixed(digits);
}

function parseMinorInt(raw: string): number {
  const text = raw.trim();
  if (!/^\d+$/.test(text)) {
    return Number.NaN;
  }
  return parseInt(text, 10);
}

// ---- черновик варианта (строковые поля — значения можно стирать) ----

type WinnerDraft = { users: string; perUser: string };

type OptionDraft = {
  kind: StarsPurchaseOption["kind"];
  stars: string;
  currency: string;
  amount: string;
  yearlyBoosts: string;
  winners: WinnerDraft[];
  enabled: boolean;
  sortOrder: string;
  version: number;
};

function newOptionDraft(kind: StarsPurchaseOption["kind"]): OptionDraft {
  return {
    kind,
    stars: "1000",
    currency: "USD",
    amount: "0.99",
    yearlyBoosts: kind === "giveaway" ? "4" : "0",
    winners: kind === "giveaway" ? [{ users: "1", perUser: "1000" }] : [],
    enabled: true,
    sortOrder: "100",
    version: 0
  };
}


function validOptionDraft(draft: OptionDraft): boolean {
  const stars = parseMinorInt(draft.stars);
  const amount = parseMajorAmount(draft.amount, currencyFractionDigits(draft.currency));
  if (!Number.isFinite(stars) || stars <= 0 || !Number.isFinite(amount) || amount <= 0) {
    return false;
  }
  if (!/^[A-Za-z]{3}$/.test(draft.currency.trim())) {
    return false;
  }
  const boosts = parseMinorInt(draft.yearlyBoosts || "0");
  if (!Number.isFinite(boosts) || boosts < 0 || boosts > 100) {
    return false;
  }
  const order = parseMinorInt(draft.sortOrder || "0");
  if (!Number.isFinite(order) || order < 0) {
    return false;
  }
  if (draft.kind === "giveaway") {
    return draft.winners.every((winner) => {
      const users = parseMinorInt(winner.users);
      const perUser = parseMinorInt(winner.perUser);
      return Number.isFinite(users) && users > 0 &&
        Number.isFinite(perUser) && perUser > 0 &&
        users * perUser === stars;
    });
  }
  return true;
}

function optionDraftWinnerInvalid(draft: OptionDraft, winner: WinnerDraft): boolean {
  if (draft.kind !== "giveaway") {
    return false;
  }
  const stars = parseMinorInt(draft.stars);
  const users = parseMinorInt(winner.users);
  const perUser = parseMinorInt(winner.perUser);
  return !(Number.isFinite(users) && users > 0 &&
    Number.isFinite(perUser) && perUser > 0 &&
    users * perUser === stars);
}

function optionPayloadFromDraft(draft: OptionDraft) {
  const stars = parseMinorInt(draft.stars);
  const digits = currencyFractionDigits(draft.currency);
  return {
    kind: draft.kind,
    stars,
    currency: draft.currency.trim().toUpperCase(),
    amount: parseMajorAmount(draft.amount, digits),
    yearly_boosts: parseMinorInt(draft.yearlyBoosts || "0"),
    winners: draft.winners.map((winner) => ({
      users: parseMinorInt(winner.users),
      per_user_stars: parseMinorInt(winner.perUser)
    })),
    enabled: draft.enabled,
    sort_order: parseMinorInt(draft.sortOrder || "0"),
    expected_version: draft.version
  };
}

// optionToDraft — черновик редактора из сохранённого варианта (раунд 60).
function optionToDraft(option: StarsPurchaseOption): OptionDraft {
  const digits = currencyFractionDigits(option.currency);
  return {
    kind: option.kind,
    stars: String(option.stars),
    currency: option.currency,
    amount: formatMajorAmount(option.amount, digits),
    yearlyBoosts: String(option.yearly_boosts ?? 0),
    winners: (option.winners ?? []).map((winner) => ({
      users: String(winner.users),
      perUser: String(winner.per_user_stars)
    })),
    enabled: option.enabled,
    sortOrder: String(option.sort_order ?? 0),
    version: option.version ?? 0
  };
}

// suggestedSplitForStars — значения новой делёжки: делим звёзды на 2, если
// делится нацело, иначе на 1 (валидность «users × per_user = stars»).
function suggestedSplitForStars(stars: number, existingUsers: number[]): WinnerDraft {
  const taken = new Set(existingUsers);
  for (const users of [2, 5, 10, 20, 50]) {
    if (!taken.has(users) && stars % users === 0) {
      return { users: String(users), perUser: String(stars / users) };
    }
  }
  return { users: "1", perUser: String(stars) };
}

const OPTION_KINDS: StarsPurchaseOption["kind"][] = ["topup", "gift", "giveaway"];

// Раунд 60: редактор реквизита внутри карточки — раньше разворот карточки
// показывал пустое тело, «просмотр и редактирование» не работали.
function CardEditor({ card, onReload }: { card: PaymentCard; onReload: () => void }) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<PaymentCard>(card);

  return (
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
          <input inputMode="numeric" value={draft.expiry_month || ""}
            onChange={(event) => {
              const parsed = parseMinorInt(event.target.value);
              setDraft({ ...draft, expiry_month: Number.isFinite(parsed) ? parsed : 0 });
            }} />
        </label>
        <label className="premium-plan-field"><span>{t("payment.expiryYear")}</span>
          <input inputMode="numeric" value={draft.expiry_year || ""}
            onChange={(event) => {
              const parsed = parseMinorInt(event.target.value);
              setDraft({ ...draft, expiry_year: Number.isFinite(parsed) ? parsed : 0 });
            }} />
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
        <span className="premium-plan-meta">
          <span>{t("premium.editPlan")}</span>
          <strong>#{card.id}</strong>
        </span>
        <ActionButton compact tone="neutral" icon={<Save size={13} />} label={t("payment.save")}
          path="/api/actions/payment-card-upsert"
          disabled={!validCard(draft)}
          payload={() => cardPayload(draft)}
          onDone={onReload} />
      </footer>
    </div>
  );
}

export function PaymentCardsBlock({ cards, onReload }: {
  cards: PaymentCard[];
  onReload: () => void;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<PaymentCard>(newCard());
  // Раунд 61: разворот панели добавления управляется состоянием через
  // onToggle — голый open={!cards.length} сбрасывался ререндером и меню
  // сворачивалось при первом же вводе значения в форму.
  const [addCardOpen, setAddCardOpen] = useState(() => !cards.length);

  return (
    <section className="surface premium-catalog-compact">
      <div className="section-head-row">
        <h2><CreditCard size={16} /> {t("payment.cardsTitle")}</h2>
        <p className="section-hint">{t("payment.cardsHint")}</p>
      </div>
      <div className="premium-plan-list">
        {cards.map((card) => (
          <details className="premium-plan-card payment-plan-card" key={card.id}>
            <summary>
              <span className="premium-plan-chevron"><ChevronDown size={16} /></span>
              <span className="premium-plan-identity">
                <strong>{card.label || maskedCard(card.card_number)}</strong>
                <span>{maskedCard(card.card_number)}</span>
              </span>
              <span className="premium-plan-summary-value">
                <small>{t("payment.expiry")}</small>
                <strong>{card.expiry_month > 0 ? `${String(card.expiry_month).padStart(2, "0")}/${card.expiry_year}` : "—"}</strong>
              </span>
              <span className={`premium-plan-state ${card.enabled ? "enabled" : ""}`}>
                <i />{card.enabled ? t("common.enabled") : t("common.disabled")}
              </span>
              <ActionButton compact tone="danger" icon={<Trash2 size={13} />} label={t("payment.delete")}
                path="/api/actions/payment-card-delete"
                payload={() => ({ id: card.id })} onDone={onReload} />
            </summary>
            <CardEditor card={card} onReload={onReload} />
          </details>
        ))}
        <details className="premium-plan-card" open={addCardOpen}
          onToggle={(event) => setAddCardOpen((event.target as HTMLDetailsElement).open)}>
          <summary>
            <span className="premium-plan-chevron"><ChevronDown size={16} /></span>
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
                <input inputMode="numeric" value={draft.expiry_month || ""}
                  onChange={(event) => {
                    const parsed = parseMinorInt(event.target.value);
                    setDraft({ ...draft, expiry_month: Number.isFinite(parsed) ? parsed : 0 });
                  }} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.expiryYear")}</span>
                <input inputMode="numeric" value={draft.expiry_year || ""}
                  onChange={(event) => {
                    const parsed = parseMinorInt(event.target.value);
                    setDraft({ ...draft, expiry_year: Number.isFinite(parsed) ? parsed : 0 });
                  }} />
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

// Раунд 60: редактор варианта покупки звёзд внутри карточки (просмотр и
// редактирование): те же поля, что у формы добавления, включая делёжки
// победителей; сохранение — stars-option-upsert.
function OptionEditor({ option, onReload }: { option: StarsPurchaseOption; onReload: () => void }) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<OptionDraft>(optionToDraft(option));

  const starsValue = parseMinorInt(draft.stars);
  const starsValid = Number.isFinite(starsValue) && starsValue > 0;
  const winnersBroken = draft.kind === "giveaway" &&
    draft.winners.some((winner) => optionDraftWinnerInvalid(draft, winner));

  function applyStars(raw: string) {
    const next = parseMinorInt(raw);
    if (!Number.isFinite(next) || next <= 0) {
      setDraft({ ...draft, stars: raw });
      return;
    }
    const winners = draft.winners.map((winner) => {
      const users = parseMinorInt(winner.users);
      if (Number.isFinite(users) && users > 0 && next % users === 0) {
        return { ...winner, perUser: String(next / users) };
      }
      return winner;
    });
    setDraft({ ...draft, stars: raw, winners });
  }

  return (
    <div className="premium-plan-editor">
      <div className="premium-plan-field-grid">
        <label className="premium-plan-field"><span>{t("payment.kind")}</span>
          <input value={t(`starsOptions.kind_${draft.kind}`)} disabled />
        </label>
        <label className="premium-plan-field"><span>{t("payment.stars")}</span>
          <input inputMode="numeric" value={draft.stars} placeholder="1000"
            onChange={(event) => applyStars(event.target.value)} />
        </label>
        <label className="premium-plan-field"><span>{t("payment.currency")}</span>
          <input maxLength={3} value={draft.currency}
            onChange={(event) => setDraft({ ...draft, currency: event.target.value.toUpperCase() })} />
        </label>
        <label className="premium-plan-field"><span>{t("payment.price")}</span>
          <input inputMode="decimal" value={draft.amount} placeholder="9.99"
            onChange={(event) => setDraft({ ...draft, amount: event.target.value })} />
        </label>
        {draft.kind === "giveaway" && (
          <label className="premium-plan-field"><span>{t("payment.yearlyBoosts")}</span>
            <input inputMode="numeric" value={draft.yearlyBoosts} placeholder="4"
              onChange={(event) => setDraft({ ...draft, yearlyBoosts: event.target.value })} />
          </label>
        )}
        {draft.kind === "giveaway" && draft.winners.map((winner, index) => (
          <div className={`winner-split-row ${optionDraftWinnerInvalid(draft, winner) ? "winner-split-invalid" : ""}`} key={index}>
            <span className="winner-split-label">{t("payment.winnerSplit", { index: index + 1 })}</span>
            <input inputMode="numeric" value={winner.users} aria-label={t("payment.winnerUsers")} placeholder="2"
              onChange={(event) => {
                const next = [...draft.winners];
                const users = parseMinorInt(event.target.value);
                if (Number.isFinite(users) && users > 0 && starsValid && starsValue % users === 0) {
                  next[index] = { users: event.target.value, perUser: String(starsValue / users) };
                } else {
                  next[index] = { ...winner, users: event.target.value };
                }
                setDraft({ ...draft, winners: next });
              }} />
            <input inputMode="numeric" value={winner.perUser} aria-label={t("payment.winnerStars")} placeholder="500"
              onChange={(event) => {
                const next = [...draft.winners];
                next[index] = { ...winner, perUser: event.target.value };
                setDraft({ ...draft, winners: next });
              }} />
            <button className="btn icon winner-split-remove" type="button"
              aria-label={t("payment.removeSplit")}
              title={t("payment.removeSplit")}
              onClick={() => setDraft({ ...draft, winners: draft.winners.filter((_, at) => at !== index) })}>
              <Trash2 size={13} />
            </button>
          </div>
        ))}
        {draft.kind === "giveaway" && (
          <div className="winner-split-actions">
            <button className="btn icon-text" type="button"
              disabled={!starsValid}
              onClick={() => {
                const split = suggestedSplitForStars(starsValue, draft.winners.map((winner) => parseMinorInt(winner.users)));
                setDraft({ ...draft, winners: [...draft.winners, split] });
              }}>
              <Plus size={13} /> {t("payment.addWinnerSplit")}
            </button>
            {winnersBroken && <small className="winner-split-hint">{t("payment.winnersHint")}</small>}
          </div>
        )}
        <label className="premium-plan-field"><span>{t("premium.sortOrder")}</span>
          <input inputMode="numeric" value={draft.sortOrder} placeholder="100"
            onChange={(event) => setDraft({ ...draft, sortOrder: event.target.value })} />
        </label>
        <label className="gift-switch">
          <input type="checkbox" checked={draft.enabled}
            onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />
          <span className="gift-switch-track"><span /></span>
          {draft.enabled ? t("common.enabled") : t("common.disabled")}
        </label>
      </div>
      <footer className="premium-plan-footer">
        <span className="premium-plan-meta">
          <span>{t("premium.editPlan")}</span>
          <strong><Settings2 size={12} /> v{draft.version}</strong>
        </span>
        <ActionButton compact tone="neutral" icon={<Save size={13} />} label={t("payment.save")}
          path="/api/actions/stars-option-upsert"
          disabled={!validOptionDraft(draft)}
          payload={() => optionPayloadFromDraft(draft)}
          onDone={onReload} />
      </footer>
    </div>
  );
}

export function StarsOptionsBlock({ options, onReload }: {
  options: StarsPurchaseOption[];
  onReload: () => void;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<OptionDraft>(newOptionDraft("topup"));
  const [draftKind, setDraftKind] = useState<StarsPurchaseOption["kind"]>("topup");
  // Раунд 61: разворот панели добавления управляется состоянием через
  // onToggle (см. PaymentCardsBlock).
  const [addOptionOpen, setAddOptionOpen] = useState(() => !options.length);

  const starsValue = parseMinorInt(draft.stars);
  const starsValid = Number.isFinite(starsValue) && starsValue > 0;
  const winnersBroken = draft.kind === "giveaway" &&
    draft.winners.some((winner) => optionDraftWinnerInvalid(draft, winner));

  // При изменении звёзд делёжки пересчитываются: победители сохраняются,
  // «звёзд на победителя» = stars / users (когда делится нацело).
  function applyStars(raw: string) {
    const next = parseMinorInt(raw);
    if (!Number.isFinite(next) || next <= 0) {
      setDraft({ ...draft, stars: raw });
      return;
    }
    const winners = draft.winners.map((winner) => {
      const users = parseMinorInt(winner.users);
      if (Number.isFinite(users) && users > 0 && next % users === 0) {
        return { ...winner, perUser: String(next / users) };
      }
      return winner;
    });
    setDraft({ ...draft, stars: raw, winners });
  }

  return (
    <section className="surface premium-catalog-compact">
      <div className="section-head-row">
        <h2>{t("payment.optionsTitle")}</h2>
        <p className="section-hint">{t("payment.optionsHint")}</p>
      </div>
      <div className="premium-plan-list">
        {options.map((option) => {
          const digits = currencyFractionDigits(option.currency);
          return (
            <details className="premium-plan-card payment-plan-card" key={`${option.kind}:${option.stars}:${option.currency}`}>
              <summary>
                <span className="premium-plan-chevron"><ChevronDown size={16} /></span>
                <span className="premium-plan-identity">
                  <strong>★ {option.stars}</strong>
                  <span>{t(`starsOptions.kind_${option.kind}`)}</span>
                </span>
                <span className="premium-plan-summary-value">
                  <small>{t("payment.price")}</small>
                  <strong>{option.currency} {formatMajorAmount(option.amount, digits)}</strong>
                </span>
                {(option.winners ?? []).length > 0 && (
                  <span className="premium-plan-summary-value">
                    <small>{t("payment.winnersCount")}</small>
                    <strong>{(option.winners ?? []).map((winner) => winner.users).join(", ")}</strong>
                  </span>
                )}
                <span className={`premium-plan-state ${option.enabled ? "enabled" : ""}`}>
                  <i />{option.enabled ? t("common.enabled") : t("common.disabled")}
                </span>
                <ActionButton compact tone="danger" icon={<Trash2 size={13} />} label={t("payment.delete")}
                  path="/api/actions/stars-option-delete"
                  payload={() => ({ kind: option.kind, stars: option.stars, currency: option.currency })}
                  onDone={onReload} />
              </summary>
              <OptionEditor option={option} onReload={onReload} />
            </details>
          );
        })}
        <details className="premium-plan-card" open={addOptionOpen}
          onToggle={(event) => setAddOptionOpen((event.target as HTMLDetailsElement).open)}>
          <summary>
            <span className="premium-plan-chevron"><ChevronDown size={16} /></span>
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
                    setDraft(newOptionDraft(kind));
                  }}>
                  {OPTION_KINDS.map((kind) => (
                    <option key={kind} value={kind}>{t(`starsOptions.kind_${kind}`)}</option>
                  ))}
                </select>
              </label>
              <label className="premium-plan-field"><span>{t("payment.stars")}</span>
                <input inputMode="numeric" value={draft.stars} placeholder="1000"
                  onChange={(event) => applyStars(event.target.value)} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.currency")}</span>
                <input maxLength={3} value={draft.currency}
                  onChange={(event) => setDraft({ ...draft, currency: event.target.value.toUpperCase() })} />
              </label>
              <label className="premium-plan-field"><span>{t("payment.price")}</span>
                <input inputMode="decimal" value={draft.amount} placeholder="9.99"
                  onChange={(event) => setDraft({ ...draft, amount: event.target.value })} />
              </label>
              {draft.kind === "giveaway" && (
                <label className="premium-plan-field"><span>{t("payment.yearlyBoosts")}</span>
                  <input inputMode="numeric" value={draft.yearlyBoosts} placeholder="4"
                    onChange={(event) => setDraft({ ...draft, yearlyBoosts: event.target.value })} />
                </label>
              )}
              {draft.kind === "giveaway" && draft.winners.map((winner, index) => (
                <div className={`winner-split-row ${optionDraftWinnerInvalid(draft, winner) ? "winner-split-invalid" : ""}`} key={index}>
                  <span className="winner-split-label">{t("payment.winnerSplit", { index: index + 1 })}</span>
                  <input inputMode="numeric" value={winner.users} aria-label={t("payment.winnerUsers")} placeholder="2"
                    onChange={(event) => {
                      const next = [...draft.winners];
                      const users = parseMinorInt(event.target.value);
                      if (Number.isFinite(users) && users > 0 && starsValid && starsValue % users === 0) {
                        next[index] = { users: event.target.value, perUser: String(starsValue / users) };
                      } else {
                        next[index] = { ...winner, users: event.target.value };
                      }
                      setDraft({ ...draft, winners: next });
                    }} />
                  <input inputMode="numeric" value={winner.perUser} aria-label={t("payment.winnerStars")} placeholder="500"
                    onChange={(event) => {
                      const next = [...draft.winners];
                      next[index] = { ...winner, perUser: event.target.value };
                      setDraft({ ...draft, winners: next });
                    }} />
                  <button className="btn icon winner-split-remove" type="button"
                    aria-label={t("payment.removeSplit")}
                    title={t("payment.removeSplit")}
                    onClick={() => setDraft({ ...draft, winners: draft.winners.filter((_, at) => at !== index) })}>
                    <Trash2 size={13} />
                  </button>
                </div>
              ))}
              {draft.kind === "giveaway" && (
                <div className="winner-split-actions">
                  <button className="btn icon-text" type="button"
                    disabled={!starsValid}
                    onClick={() => {
                      const split = suggestedSplitForStars(starsValue, draft.winners.map((winner) => parseMinorInt(winner.users)));
                      setDraft({ ...draft, winners: [...draft.winners, split] });
                    }}>
                    <Plus size={13} /> {t("payment.addWinnerSplit")}
                  </button>
                  {winnersBroken && <small className="winner-split-hint">{t("payment.winnersHint")}</small>}
                </div>
              )}
              <label className="premium-plan-field"><span>{t("premium.sortOrder")}</span>
                <input inputMode="numeric" value={draft.sortOrder} placeholder="100"
                  onChange={(event) => setDraft({ ...draft, sortOrder: event.target.value })} />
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
                disabled={!validOptionDraft(draft)}
                payload={() => optionPayloadFromDraft(draft)}
                onDone={() => { setDraft(newOptionDraft(draftKind)); onReload(); }} />
            </footer>
          </div>
        </details>
      </div>
    </section>
  );
}
