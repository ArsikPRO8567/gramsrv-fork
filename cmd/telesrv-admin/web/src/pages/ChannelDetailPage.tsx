import { ArrowLeft, BadgeCheck, ChevronDown, Gift, ImagePlus, Plus, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { ActionButton } from "../components/ActionButton";
import { GrantBalanceButton } from "../components/GrantBalanceButton";
import { Avatar } from "../components/Avatar";
import { AvatarModal } from "../components/AvatarModal";
import { Alert, AuditTable, Badge, JsonBlock, LoadingSurface, PageFrame, SectionHead, SplitLayout, Summary } from "../components/ui";
import { useI18n } from "../i18n";
import { ScamFakeActions, ScamFakeBadges } from "../components/flags";
import { ChannelSettingsAction, ColorAction, EmojiStatusAction, UsernameAction } from "../components/attributes";
import { channelKind, displayUsername, formatDate, formatUnix } from "../lib/format";
import type { Navigate } from "../routing";
import type { ChannelDetail, ChannelPrepaidGiveaway } from "../types";

// Раунд 60: предоплаченные розыгрыши канала (prepaidGiveaway /
// prepaidStarsGiveaway). Админка создаёт запись для конкретного канала —
// подписочную (месяцы + победители) или звёздную (звёзды + победители +
// бусты). Запуск выполняют администраторы канала в клиенте через
// payments.launchPrepaidGiveaway (список доступных приходит в
// premium.boostsStatus.prepaid_giveaways).
function PrepaidGiveawaysSection({ channelID, onChanged }: { channelID: number; onChanged: () => void }) {
  const { t } = useI18n();
  const [items, setItems] = useState<ChannelPrepaidGiveaway[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [kind, setKind] = useState<"premium" | "stars">("premium");
  const [months, setMonths] = useState("3");
  const [stars, setStars] = useState("1000");
  const [quantity, setQuantity] = useState("1");
  const [boosts, setBoosts] = useState("0");

  async function load() {
    setError("");
    try {
      const next = await api.prepaidGiveaways(channelID);
      setItems(next.giveaways ?? []);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [channelID]);

  const parsedQuantity = Number.parseInt(quantity, 10);
  const parsedMonths = Number.parseInt(months, 10);
  const parsedStars = Number.parseInt(stars, 10);
  const parsedBoosts = Number.parseInt(boosts, 10);
  const valid = parsedQuantity > 0 && (kind === "premium"
    ? Number.isInteger(parsedMonths) && parsedMonths > 0 && parsedMonths <= 120
    : Number.isInteger(parsedStars) && parsedStars > 0 &&
      parsedStars % parsedQuantity === 0) &&
    Number.isInteger(parsedBoosts) && parsedBoosts >= 0;

  return (
    <section className="section-block">
      <SectionHead title={t("prepaid.title")} text={t("prepaid.hint")} action={
        <button className="btn icon-text" type="button" onClick={() => void load()} disabled={loading}>
          <RefreshCw size={15} /> {t("common.refresh")}
        </button>
      } />
      {error && <Alert>{error}</Alert>}
      <div className="premium-plan-field-grid">
        <label className="premium-plan-field"><span>{t("prepaid.kind")}</span>
          <select value={kind}
            onChange={(event) => setKind(event.target.value as "premium" | "stars")}>
            <option value="premium">{t("prepaid.kindPremium")}</option>
            <option value="stars">{t("prepaid.kindStars")}</option>
          </select>
        </label>
        {kind === "premium" && (
          <label className="premium-plan-field"><span>{t("premium.months")}</span>
            <input inputMode="numeric" value={months}
              onChange={(event) => setMonths(event.target.value)} />
          </label>
        )}
        {kind === "stars" && (
          <label className="premium-plan-field"><span>{t("prepaid.stars")}</span>
            <input inputMode="numeric" value={stars}
              onChange={(event) => setStars(event.target.value)} />
          </label>
        )}
        <label className="premium-plan-field"><span>{t("prepaid.winners")}</span>
          <input inputMode="numeric" value={quantity}
            onChange={(event) => setQuantity(event.target.value)} />
        </label>
        {kind === "stars" && (
          <label className="premium-plan-field"><span>{t("prepaid.boosts")}</span>
            <input inputMode="numeric" value={boosts}
              onChange={(event) => setBoosts(event.target.value)} />
          </label>
        )}
      </div>
      {kind === "stars" && !valid && (
        <small className="winner-split-hint">{t("prepaid.starsHint")}</small>
      )}
      <footer className="premium-plan-footer">
        <span className="premium-plan-meta">
          <span>{t("prepaid.statusHint")}</span>
        </span>
        <ActionButton compact tone="neutral" icon={<Plus size={13} />} label={t("prepaid.create")}
          path="/api/actions/prepaid-giveaway-create"
          disabled={!valid}
          payload={() => ({
            channel_id: channelID, kind,
            months: kind === "premium" ? parsedMonths : 0,
            stars: kind === "stars" ? parsedStars : 0,
            quantity: parsedQuantity,
            boosts: kind === "stars" ? parsedBoosts : 0
          })}
          onDone={() => { void load(); onChanged(); }} />
      </footer>
      {items.length > 0 && (
        <div className="premium-plan-list">
          {items.map((item) => (
            <details className="premium-plan-card payment-plan-card" key={item.id}>
              <summary>
                <span className="premium-plan-chevron"><ChevronDown size={16} /></span>
                <span className="premium-plan-identity">
                  <strong><Gift size={14} /> {t("prepaid.idLabel", { id: item.giveaway_id })}</strong>
                  <span>{item.kind === "premium"
                    ? t("prepaid.kindSummaryPremium", { months: item.months })
                    : t("prepaid.kindSummaryStars", { stars: item.stars })}</span>
                </span>
                <span className="premium-plan-summary-value">
                  <small>{t("prepaid.winners")}</small>
                  <strong>{item.quantity}</strong>
                </span>
                {item.boosts > 0 && (
                  <span className="premium-plan-summary-value">
                    <small>{t("prepaid.boosts")}</small>
                    <strong>{item.boosts}</strong>
                  </span>
                )}
                <span className={`premium-plan-state ${item.status === "available" ? "enabled" : ""}`}>
                  <i />{item.status === "available" ? t("prepaid.available") : t("prepaid.launched")}
                </span>
              </summary>
              <div className="premium-plan-editor">
                <div className="summary-grid">
                  <Summary label={t("prepaid.created")} value={formatUnix(item.created_at) || "-"} />
                  <Summary label={t("prepaid.createdBy")} value={String(item.created_by)} mono />
                  {item.status === "launched" && (
                    <>
                      <Summary label={t("prepaid.launchedAt")} value={formatUnix(item.launched_at ?? 0) || "-"} />
                      <Summary label={t("prepaid.launchedBy")} value={String(item.launched_by ?? 0)} mono />
                    </>
                  )}
                </div>
              </div>
            </details>
          ))}
        </div>
      )}
      {loading && <div className="loading-line">{t("common.loading")}</div>}
    </section>
  );
}

export function ChannelDetailPage({ id, navigate }: { id: number; navigate: Navigate }) {
  const { t } = useI18n();
  const [detail, setDetail] = useState<ChannelDetail | null>(null);
  const [error, setError] = useState("");
  const [avatarOpen, setAvatarOpen] = useState(false);
  const [avatarRefresh, setAvatarRefresh] = useState(0);

  async function load() {
    setError("");
    try {
      setDetail(await api.channel(id));
    } catch (err) {
      setError(errorMessage(err));
    }
  }

  useEffect(() => {
    void load();
  }, [id]);

  if (error) {
    return <Alert>{error}</Alert>;
  }
  if (!detail) {
    return <LoadingSurface label={t("channel.loadingDetail")} />;
  }

  const ch = detail.Channel;
  return (
    <PageFrame
      title={`${channelKind(ch, t)} #${ch.ID}`}
      eyebrow={t("channel.detailProfile")}
      actions={<button className="btn icon-text" onClick={() => navigate("/channels")}><ArrowLeft size={15} /> {t("common.backToList")}</button>}
    >
      <SplitLayout
        main={
          <div className="stacked-sections">
            <section className="entity-head">
              <div className="entity-identity">
                <Avatar id={ch.ID} kind="channel" label={ch.Title || ch.Username} size={64} refreshKey={avatarRefresh} />
                <div>
                <div className="entity-title">{ch.Title || "-"}</div>
                <div className="entity-subtitle">{displayUsername(ch.Username) || t("account.noUsername")} · {t("channel.creator", { id: ch.CreatorUserID })}</div>
                </div>
              </div>
              <div className="entity-badges">
                <Badge>{channelKind(ch, t)}</Badge>
                {ch.Verified ? <Badge tone="good">{t("common.verified")}</Badge> : <Badge>{t("account.notVerified")}</Badge>}
                <ScamFakeBadges scam={ch.Scam} fake={ch.Fake} />
                {ch.Deleted ? <Badge tone="danger">{t("common.deleted")}</Badge> : <Badge>{t("common.valid")}</Badge>}
              </div>
            </section>
            <div className="summary-grid">
              <Summary label={t("channel.channelID")} value={String(ch.ID)} mono />
              <Summary label="access_hash" value={String(ch.AccessHash)} mono />
              <Summary label={t("common.members")} value={`${ch.ParticipantsCount} / ${t("common.admins")} ${ch.AdminsCount}`} />
              <Summary label={t("channel.governance")} value={t("channel.governanceValue", { banned: ch.BannedCount, kicked: ch.KickedCount })} />
              <Summary label={t("channel.flags")} value={`broadcast=${ch.Broadcast} megagroup=${ch.Megagroup} forum=${ch.Forum}`} />
              <Summary label="top / pinned / PTS" value={`${ch.TopMessageID} / ${ch.PinnedMessageID} / ${ch.PTS}`} />
              <Summary label={t("account.createdAt")} value={formatUnix(ch.Date) || "-"} />
              <Summary label={t("common.updatedAt")} value={formatDate(ch.UpdatedAt) || "-"} />
            </div>
            <PrepaidGiveawaysSection channelID={ch.ID} onChanged={load} />
            {ch.About && <p className="about-text">{ch.About}</p>}
            <section className="section-block">
              <SectionHead title={t("account.recentAdminOps")} text={t("account.recent30Audit")} />
              <AuditTable rows={detail.AuditLogs} />
            </section>
            <section className="section-block">
              <SectionHead title={t("channel.rawRow")} text={t("channel.rawRowText")} />
              <JsonBlock value={detail.ChannelJSON} />
            </section>
          </div>
        }
        side={
          <section className="action-dock">
            <div className="dock-title">{t("channel.actionDock")}</div>
            <GrantBalanceButton
              label={t("account.grantStars")}
              channelId={ch.ID}
              onDone={load}
            />
            <ActionButton
              label={ch.Verified ? t("channel.clearVerified") : t("channel.setVerified")}
              icon={<BadgeCheck size={15} />}
              tone="warn"
              path="/api/actions/set-channel-verified"
              payload={() => ({ channel_id: ch.ID, verified: !ch.Verified })}
              onDone={load}
            />
            <ScamFakeActions idKey="channel_id" id={ch.ID} path="/api/actions/set-channel-flags" scam={ch.Scam} fake={ch.Fake} onDone={load} />
            <div className="dock-title">{t("attr.settings")}</div>
            <ChannelSettingsAction channel={ch} onDone={load} />
            <div className="dock-title">{t("attr.attributes")}</div>
            <button className="btn icon-text" type="button" onClick={() => setAvatarOpen(true)}><ImagePlus size={15} /> {t("avatar.change")}</button>
            <UsernameAction idKey="channel_id" id={ch.ID} path="/api/actions/set-channel-username" current={ch.Username} onDone={load} />
            <ColorAction idKey="channel_id" id={ch.ID} path="/api/actions/set-channel-color" onDone={load} />
            <EmojiStatusAction idKey="channel_id" id={ch.ID} path="/api/actions/set-channel-emoji-status" onDone={load} />
          </section>
        }
      />
      {avatarOpen && <AvatarModal kind="channel" id={ch.ID} onClose={() => setAvatarOpen(false)} onDone={() => { setAvatarRefresh((value) => value + 1); void load(); }} />}
    </PageFrame>
  );
}
