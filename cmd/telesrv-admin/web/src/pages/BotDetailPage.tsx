import { ArrowLeft, BadgeCheck, ImagePlus, KeyRound, TrendingUp, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { ActionButton } from "../components/ActionButton";
import { GrantBalanceButton } from "../components/GrantBalanceButton";
import { Avatar } from "../components/Avatar";
import { AvatarModal } from "../components/AvatarModal";
import { CopyBotTokenModal } from "../components/CopyBotTokenModal";
import { Alert, AuditTable, Badge, LoadingSurface, PageFrame, SectionHead, SplitLayout, Summary } from "../components/ui";
import { ScamFakeActions, ScamFakeBadges } from "../components/flags";
import { ColorAction, EmojiStatusAction, FactcheckerAction, ProfileAction, SmsJobsAction, UsernameAction } from "../components/attributes";
import { useI18n } from "../i18n";
import { displayUsername, formatDate } from "../lib/format";
import type { Navigate } from "../routing";
import type { BotDetail } from "../types";
import { permissionBotTokenRead, useCan } from "../permissions";

export function BotDetailPage({ id, navigate }: { id: number; navigate: Navigate }) {
  const { t } = useI18n();
  const [detail, setDetail] = useState<BotDetail | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [avatarOpen, setAvatarOpen] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(false);
  const [avatarRefresh, setAvatarRefresh] = useState(0);
  // Раунд 56: редактор популярности бота (месячная аудитория + флаг
  // is_popular_bot для bots.getPopularAppBots).
  const [monthlyUsers, setMonthlyUsers] = useState("");
  const [popularFlag, setPopularFlag] = useState(false);
  const canReadToken = useCan(permissionBotTokenRead);

  async function load() {
    setBusy(true);
    setError("");
    try {
      setDetail(await api.bot(id));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void load();
  }, [id]);

  useEffect(() => {
    if (!detail) return;
    setMonthlyUsers(detail.Bot.MonthlyUsers > 0 ? String(detail.Bot.MonthlyUsers) : "");
    setPopularFlag(detail.Bot.PopularBot);
  }, [detail?.Bot.ID, detail?.Bot.MonthlyUsers, detail?.Bot.PopularBot]);

  if (error) {
    return <Alert>{error}</Alert>;
  }
  if (!detail) {
    return <LoadingSurface label={busy ? t("bots.loadingDetail") : t("account.waitingData")} />;
  }

  const bot = detail.Bot;
  const botName = `${bot.FirstName} ${bot.LastName}`.trim();
  const popularityUsers = Number(monthlyUsers.trim() || "0");
  return (
    <PageFrame
      title={t("bots.detailTitle", { id: bot.ID })}
      eyebrow={t("bots.profile")}
      actions={<button className="btn icon-text" onClick={() => navigate("/bots")}><ArrowLeft size={15} /> {t("common.backToList")}</button>}
    >
      <SplitLayout
        main={
          <div className="stacked-sections">
            <section className="entity-head">
              <div className="entity-identity">
                <Avatar id={bot.ID} label={botName || bot.Username} size={64} refreshKey={avatarRefresh} />
                <div>
                <div className="entity-title">{botName || t("bots.unnamed")}</div>
                <div className="entity-subtitle">{displayUsername(bot.Username) || t("account.noUsername")}</div>
                </div>
              </div>
              <div className="entity-badges">
                <Badge tone={bot.System ? "warn" : "neutral"}>{bot.System ? t("bots.system") : t("bots.user")}</Badge>
                {bot.Verified ? <Badge tone="good">{t("common.verified")}</Badge> : <Badge>{t("account.notVerified")}</Badge>}
                <ScamFakeBadges scam={bot.Scam} fake={bot.Fake} />
              </div>
            </section>
            <div className="summary-grid">
              <Summary label={t("bots.botID")} value={String(bot.ID)} mono />
              <Summary label={t("bots.owner")} value={bot.OwnerUserID > 0 ? `${bot.OwnerUserID} ${displayUsername(detail.OwnerUsername)}`.trim() : t("common.none")} />
              <Summary label={t("bots.type")} value={bot.System ? t("bots.system") : t("bots.user")} />
              <Summary label={t("common.updatedAt")} value={formatDate(bot.UpdatedAt) || "-"} />
              <Summary label={t("account.createdAt")} value={formatDate(bot.CreatedAt) || "-"} />
            </div>
            {!bot.System && (
              <section className="section-block">
                <SectionHead title={t("bots.popularityTitle")} text={t("bots.popularityHint")} />
                <div className="premium-operation-bar">
                  <label className="form-field">
                    <span>{t("bots.monthlyUsers")}</span>
                    <input aria-label={t("bots.monthlyUsers")} type="number" min={0} value={monthlyUsers}
                      placeholder="0"
                      onChange={(event) => setMonthlyUsers(event.target.value)} />
                  </label>
                  <label className="form-field">
                    <span>{t("bots.popular")}</span>
                    <label className="gift-switch">
                      <input type="checkbox" checked={popularFlag}
                        onChange={(event) => setPopularFlag(event.target.checked)} />
                      <span className="gift-switch-track"><span /></span>
                      {popularFlag ? t("common.enabled") : t("common.disabled")}
                    </label>
                  </label>
                  <div className="premium-action-submit">
                    <ActionButton compact tone="neutral" icon={<TrendingUp size={14} />} label={t("bots.savePopularity")}
                      path="/api/actions/set-bot-popularity"
                      disabled={!Number.isSafeInteger(popularityUsers) || popularityUsers < 0}
                      payload={() => ({ bot_user_id: bot.ID, monthly_users: popularityUsers, popular: popularFlag })}
                      onDone={load} />
                  </div>
                </div>
              </section>
            )}
            {detail.About && <p className="about-text">{detail.About}</p>}
            {detail.Description && detail.Description.trim() !== detail.About.trim() && <p className="about-text">{detail.Description}</p>}
            <section className="section-block">
              <SectionHead title={t("account.recentAdminOps")} text={t("account.recent30Audit")} />
              <AuditTable rows={detail.AuditLogs} />
            </section>
          </div>
        }
        side={
          <section className="action-dock">
            <div className="dock-title">{t("bots.actionDock")}</div>
            <div className="action-stack">
              <GrantBalanceButton
                label={t("account.grantStars")}
                userId={bot.ID}
                onDone={load}
              />
              <ActionButton
                label={bot.Verified ? t("account.clearVerified") : t("account.setVerified")}
                icon={<BadgeCheck size={15} />}
                tone="neutral"
                path="/api/actions/set-verified"
                payload={() => ({ user_id: bot.ID, verified: !bot.Verified })}
                onDone={load}
              />
            </div>
            <ScamFakeActions idKey="user_id" id={bot.ID} path="/api/actions/set-account-flags" scam={bot.Scam} fake={bot.Fake} onDone={load} />
            <FactcheckerAction id={bot.ID} factchecker={detail.Factchecker} onDone={load} />
            <SmsJobsAction id={bot.ID} smsjobs={detail.SMSJobsAvailable} onDone={load} />
            <div className="dock-title">{t("attr.attributes")}</div>
            {!bot.System && <button className="btn icon-text" type="button" onClick={() => setAvatarOpen(true)}><ImagePlus size={15} /> {t("avatar.change")}</button>}
            {!bot.System && <ProfileAction id={bot.ID} firstName={bot.FirstName} lastName={bot.LastName} onDone={load} />}
            <UsernameAction idKey="user_id" id={bot.ID} path="/api/actions/set-account-username" current={bot.Username} onDone={load} />
            <ColorAction idKey="user_id" id={bot.ID} path="/api/actions/set-account-color" onDone={load} />
            <EmojiStatusAction idKey="user_id" id={bot.ID} path="/api/actions/set-account-emoji-status" onDone={load} />
            {bot.System ? (
              <p className="bot-create-note">{t("bots.systemHint")}</p>
            ) : (
              <div className="danger-zone">
                {canReadToken && <button className="btn icon-text" type="button" onClick={() => setTokenOpen(true)}><KeyRound size={15} /> {t("bots.copyToken")}</button>}
                <ActionButton
                  label={t("bots.delete")}
                  icon={<Trash2 size={15} />}
                  tone="danger"
                  path="/api/actions/delete-bot"
                  payload={() => ({ bot_user_id: bot.ID })}
                  onDone={() => navigate("/bots")}
                />
                <p className="bot-create-note">{t("bots.deleteHint")}</p>
              </div>
            )}
          </section>
        }
      />
      {avatarOpen && <AvatarModal kind="user" id={bot.ID} onClose={() => setAvatarOpen(false)} onDone={() => { setAvatarRefresh((value) => value + 1); void load(); }} />}
      {tokenOpen && <CopyBotTokenModal botID={bot.ID} onClose={() => setTokenOpen(false)} />}
    </PageFrame>
  );
}
