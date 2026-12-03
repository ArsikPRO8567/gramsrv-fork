import { Check, CheckCircle2, CircleAlert, FileJson, Loader2, Play, X } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { api, errorMessage } from "../api";
import { useI18n } from "../i18n";
import type { CommandResult, ServiceAccountRow } from "../types";
import { Alert, JsonBlock } from "./ui";

// Раунды 54–55: выдача Stars/TON из панели управления. Валюта и тип транзакции
// выбираются оператором (Fragment / Google Play / App Store / Реклама / Бот для
// покупки звёзд / «Unknown User»), комментарий транзакции опционален и не
// копируется из причины аудита. Для «Unknown User» можно выбрать отправителя —
// любой аккаунт с флагом service_account (по умолчанию 777000). Сервер
// сопровождает выдачу сервисным сообщением
// (messageActionGiftStars / messageActionGiftTon) от выбранного отправителя с
// ценами продуктивного сервера и transaction_id транзакции леджера.
const TRANSACTION_TYPES = ["telegram", "fragment", "google_play", "app_store", "ads", "bot"] as const;
const TON_UNIT = 1_000_000_000;
const TON_MAX = 1_000_000; // 1e15 нанотонов — серверный потолок
const STARS_MAX = 1_000_000_000;

type Currency = "stars" | "ton";

function amountUnits(value: string, currency: Currency): number | null {
  const trimmed = value.trim();
  if (!trimmed) return null;
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed) || parsed <= 0) return null;
  if (currency === "stars") {
    return Number.isInteger(parsed) && parsed <= STARS_MAX ? parsed : null;
  }
  if (parsed > TON_MAX) return null;
  const nanoton = Math.round(parsed * TON_UNIT);
  return nanoton > 0 ? nanoton : null;
}

export function GrantBalanceButton({
  label,
  userId,
  channelId,
  onDone
}: {
  label: string;
  userId?: number;
  channelId?: number;
  onDone?: () => void;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const [currency, setCurrency] = useState<Currency>("stars");
  const [txType, setTxType] = useState<(typeof TRANSACTION_TYPES)[number]>("telegram");
  const [amount, setAmount] = useState("");
  const [comment, setComment] = useState("");
  const [reason, setReason] = useState("");
  const [result, setResult] = useState<CommandResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  // Раунд 55: отправитель «неизвестного пользователя» — аккаунты с флагом
  // service_account (GET /api/service-accounts); 0 = 777000.
  const [senderID, setSenderID] = useState(0);
  const [serviceAccounts, setServiceAccounts] = useState<ServiceAccountRow[]>([]);

  // Раунд 55: отправитель «неизвестного пользователя» — ВСЕ аккаунты и боты из
  // таблицы users с флагом service_account (GET /api/service-accounts);
  // 0 = 777000. Раунд 56: список загружается при открытии модалки независимо
  // от типа транзакции (мгновенный выбор после переключения на «Unknown
  // user»), повторная попытка при повторном открытии после сбоя.
  useEffect(() => {
    if (!open || serviceAccounts.length > 0) return;
    api.serviceAccounts().then((res) => setServiceAccounts(res.rows ?? [])).catch(() => setServiceAccounts([]));
  }, [open, serviceAccounts.length]);

  // 777000 присутствует в списке по флагу service_account — дубль опции
  // «по умолчанию» не нужен.
  const hasDefault777000 = serviceAccounts.some((row) => row.ID === 777000);

  function reset() {
    setReason("");
    setResult(null);
    setError("");
  }

  const units = amountUnits(amount, currency);
  const targetId = channelId ?? userId ?? 0;

  function payload(): Record<string, unknown> {
    const body: Record<string, unknown> = {
      amount: units,
      currency,
      transaction_type: txType
    };
    if (channelId) {
      body.channel_id = channelId;
    } else {
      body.user_id = userId;
    }
    if (txType === "telegram" && senderID) {
      body.sender_user_id = senderID;
    }
    const commentText = comment.trim();
    if (commentText) {
      body.comment = commentText;
    }
    return body;
  }

  async function run(confirm: boolean) {
    if (!reason.trim()) {
      setError(t("action.reasonRequired"));
      return;
    }
    if (units == null) {
      setError(t("grant.amountInvalid"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const commandResult = await api.action("/api/actions/grant-stars", { ...payload(), reason, confirm });
      setResult(commandResult);
      if (confirm) {
        onDone?.();
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  const canConfirm = Boolean(result?.dry_run && !result.error);
  const previewPayload = useMemo(() => {
    try {
      return payload();
    } catch (err) {
      return { payload_error: errorMessage(err) };
    }
  }, [open, currency, txType, units, comment, senderID]);

  return (
    <>
      <button className="btn icon-text" type="button" onClick={() => { reset(); setOpen(true); }}>
        {label}
      </button>
      {open && createPortal(
        <div className="modal-backdrop" role="presentation">
          <section className="modal command-modal" role="dialog" aria-modal="true" aria-label={label}>
            <div className="modal-head">
              <div>
                <div className="eyebrow">{t("action.flow")}</div>
                <h2>{label}</h2>
              </div>
              <button className="icon-btn" type="button" onClick={() => setOpen(false)} aria-label={t("action.close")}><X size={15} /></button>
            </div>
            <div className="command-body">
              <div className="command-steps">
                <div className={`command-step ${reason.trim() ? "done" : "active"}`}>
                  <span>1</span><strong>{t("action.stepReason")}</strong>
                </div>
                <div className={`command-step ${result?.dry_run ? "done" : reason.trim() ? "active" : ""}`}>
                  <span>2</span><strong>{t("action.stepDryRun")}</strong>
                </div>
                <div className={`command-step ${result && !result.dry_run && !result.error ? "done" : canConfirm ? "active" : ""}`}>
                  <span>3</span><strong>{t("action.stepConfirm")}</strong>
                </div>
              </div>
              <div className="form-row-pair">
                <label className="form-field">
                  <span>{t("grant.currency")}</span>
                  <select value={currency} onChange={(event) => { setCurrency(event.target.value as Currency); setResult(null); }}>
                    <option value="stars">{t("grant.currencyStars")}</option>
                    <option value="ton">{t("grant.currencyTon")}</option>
                  </select>
                </label>
                <label className="form-field">
                  <span>{t("grant.transactionType")}</span>
                  <select value={txType} onChange={(event) => { setTxType(event.target.value as (typeof TRANSACTION_TYPES)[number]); setResult(null); }}>
                    <option value="telegram">{t("grant.txTelegram")}</option>
                    <option value="fragment">{t("grant.txFragment")}</option>
                    <option value="google_play">{t("grant.txGooglePlay")}</option>
                    <option value="app_store">{t("grant.txAppStore")}</option>
                    <option value="ads">{t("grant.txAds")}</option>
                    <option value="bot">{t("grant.txBot")}</option>
                  </select>
                </label>
              </div>
              {txType === "telegram" && (
                <label className="form-field">
                  <span>{t("grant.sender")}</span>
                  <select value={String(senderID)} onChange={(event) => { setSenderID(Number(event.target.value)); setResult(null); }}>
                    {!hasDefault777000 && <option value="0">{t("grant.senderDefault")}</option>}
                    {serviceAccounts.map((row) => {
                      const name = `${row.FirstName ?? ""} ${row.LastName ?? ""}`.trim();
                      const label = row.ID === 777000
                        ? `777000${row.Username ? ` · @${row.Username}` : ""} · ${t("grant.senderDefault")}`
                        : `${row.ID}${row.Bot ? " · bot" : ""}${name ? ` · ${name}` : ""}${row.Username ? ` · @${row.Username}` : ""}`;
                      return <option key={row.ID} value={row.ID}>{label}</option>;
                    })}
                  </select>
                  <small className="bot-create-note">{t("grant.senderHint")}</small>
                </label>
              )}
              <label className="form-field">
                <span>{currency === "ton" ? t("grant.amountTon") : t("grant.amountStars")}</span>
                <input
                  aria-label={currency === "ton" ? t("grant.amountTon") : t("grant.amountStars")}
                  value={amount}
                  onChange={(event) => { setAmount(event.target.value); setResult(null); }}
                  type="number"
                  min={currency === "ton" ? "0.000000001" : "1"}
                  step={currency === "ton" ? "0.000000001" : "1"}
                  placeholder={currency === "ton" ? t("grant.amountTonHint") : t("grant.amountStarsHint")}
                />
              </label>
              <label className="form-field">
                <span>{t("grant.comment")}</span>
                <input
                  aria-label={t("grant.comment")}
                  value={comment}
                  onChange={(event) => setComment(event.target.value)}
                  type="text"
                  maxLength={512}
                  placeholder={t("grant.commentHint")}
                />
              </label>
              <label className="form-field">
                <span>{t("action.reason")}</span>
                <textarea value={reason} onChange={(event) => setReason(event.target.value)} rows={3} placeholder={t("action.reasonPlaceholder")} />
              </label>
              <p className="bot-create-note">{t("grant.serviceMessageHint")}</p>
              <div className="command-preview">
                <div className="preview-head"><FileJson size={14} /> {t("action.requestPreview")}</div>
                <JsonBlock value={JSON.stringify(previewPayload, null, 2)} />
              </div>
              {error && <Alert>{error}</Alert>}
              {result && (
                <div className="result-box">
                  <div className="result-title">
                    {result.error ? <CircleAlert size={16} /> : <CheckCircle2 size={16} />}
                    <strong>{result.message || result.error || t("action.result")}</strong>
                  </div>
                  <div className="result-line"><span>{t("action.commandID")}</span><strong>{result.command_id}</strong></div>
                  <div className="result-line"><span>{t("action.status")}</span><strong>{result.status}</strong></div>
                  <div className="result-line"><span>{t("action.dryRun")}</span><strong>{result.dry_run ? t("common.yes") : t("common.no")}</strong></div>
                  <div className="result-message">{result.message || result.error}</div>
                  {result.details && Object.keys(result.details).length > 0 && <JsonBlock value={JSON.stringify(result.details, null, 2)} />}
                </div>
              )}
            </div>
            <div className="modal-actions">
              <button className="btn" type="button" onClick={() => setOpen(false)}>{t("common.close")}</button>
              <button className="btn icon-text" type="button" onClick={() => run(false)} disabled={busy}>
                {busy ? <Loader2 size={15} className="spin" /> : <Play size={15} />}
                {result ? t("action.runAgain") : t("action.runDry")}
              </button>
              <button className="btn danger icon-text" type="button" onClick={() => run(true)} disabled={busy || !canConfirm}>
                <CheckCircle2 size={15} />
                {t("action.confirm")}
              </button>
            </div>
          </section>
        </div>,
        document.body
      )}
      {targetId === 0 && null}
    </>
  );
}
