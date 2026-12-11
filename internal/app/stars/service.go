// Package stars 实现 Stars 本地账本应用服务：余额查询、贷记/借记、流水分页，
// 以及「惰性首读授予」起始余额（靠 stars_balances.granted 布尔幂等，新老账号都覆盖、
// 无需回填迁移）。原子性由 store 事务保证；本层只做校验 + 授予策略。
package stars

import (
	"context"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Service 是 Stars 账本应用服务。
type Service struct {
	store         store.StarsStore
	purchaseStore store.StarsPurchaseStore
	grantAmount   int64
	now           func() time.Time
}

// Option 配置 Service。
type Option func(*Service)

// WithStartingGrant 设置惰性首读授予的起始余额；amount<=0 关闭自动授予。
func WithStartingGrant(amount int64) Option {
	return func(s *Service) { s.grantAmount = amount }
}

// WithPurchaseStore enables the atomic fiat Stars checkout aggregate.
func WithPurchaseStore(st store.StarsPurchaseStore) Option {
	return func(s *Service) { s.purchaseStore = st }
}

// WithClock 注入时钟（测试用）。
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// NewService 创建 Stars 账本服务，默认起始授予 domain.DefaultStarsStartingGrant。
func NewService(st store.StarsStore, opts ...Option) *Service {
	s := &Service{store: st, grantAmount: domain.DefaultStarsStartingGrant, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// ensureGranted 惰性应用一次起始授予（幂等），返回最新余额。
func (s *Service) ensureGranted(ctx context.Context, userID int64) (domain.StarsBalance, error) {
	if s.grantAmount > 0 {
		bal, _, err := s.store.EnsureGrant(ctx, userID, s.grantAmount, int(s.now().Unix()))
		return bal, err
	}
	return s.store.GetBalance(ctx, userID)
}

// GetBalance 返回账号余额，首读时惰性授予起始余额。
func (s *Service) GetBalance(ctx context.Context, userID int64) (domain.StarsBalance, error) {
	return s.ensureGranted(ctx, userID)
}

// TotalReceived возвращает «Всего поступлений» (раунд 47, статистика
// пополнения баланса): сумму кредитных проводок леджера за всё время.
// Реализуется опционально — изолированные фейковые stores без метода дают 0
// (RPC-слой трактует отсутствие как «статистика недоступна», как для TON).
func (s *Service) TotalReceived(ctx context.Context, userID int64) (int64, error) {
	reader, ok := s.store.(interface {
		TotalReceived(ctx context.Context, userID int64) (int64, error)
	})
	if !ok || userID <= 0 {
		return 0, nil
	}
	return reader.TotalReceived(ctx, userID)
}

// ReceivedDaily возвращает дневные суммы кредитных проводок (раунд 48, график
// статистики баланса). Опционально, как TotalReceived: сторы без метода дают
// пустую серию — RPC оставляет нейтральный StatsGraphError-стаб.
func (s *Service) ReceivedDaily(ctx context.Context, userID int64) ([]domain.StarsDailyPoint, error) {
	reader, ok := s.store.(interface {
		ReceivedDaily(ctx context.Context, userID int64) ([]domain.StarsDailyPoint, error)
	})
	if !ok || userID <= 0 {
		return nil, nil
	}
	return reader.ReceivedDaily(ctx, userID)
}

// Credit 为账号入账（amount>0）。
func (s *Service) Credit(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, title, desc string) (domain.StarsBalance, error) {
	if amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	return s.store.Credit(ctx, userID, amount, reason, peer, int(s.now().Unix()), title, desc)
}

// CreditFlags 贷记并携带官方投影属性（礼物载荷/退款标志）。
func (s *Service) CreditFlags(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, flags domain.StarsLedgerFlags) (domain.StarsBalance, error) {
	if amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	// 无对手方文本：礼物/退款由客户端按 flags 与 stargift 本地化渲染。
	return s.store.CreditFlags(ctx, userID, amount, reason, peer, int(s.now().Unix()), "", "", flags)
}

// CreditWithTransactionID (раунд 55) — кредит с заранее заданным публичным
// transaction_id и опциональным описанием транзакции: админ-выдача звёзд
// привязывает сервисное сообщение messageActionGiftStars к строке леджера.
func (s *Service) CreditWithTransactionID(ctx context.Context, userID, amount int64,
	reason domain.StarsTransactionReason, peer domain.Peer, title, desc, transactionID string) (domain.StarsBalance, error) {
	if amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	return s.store.CreditFlags(ctx, userID, amount, reason, peer, int(s.now().Unix()), title, desc,
		domain.StarsLedgerFlags{TransactionID: transactionID})
}

// Debit 从账号扣款（amount>0），余额不足返回 domain.ErrStarsInsufficient。
// 先确保起始授予已应用，避免新账号在尚未首读余额前借记被误判余额不足。
func (s *Service) Debit(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, title, desc string) (domain.StarsBalance, error) {
	return s.DebitFlags(ctx, userID, amount, reason, peer, domain.StarsLedgerFlags{}, title, desc)
}

// DebitFlags 借记并携带官方投影属性（礼物载荷/退款标志）。无文本变体由
// flags 驱动客户端本地化（title/desc 留空即不携带英文文案）。
func (s *Service) DebitFlags(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, flags domain.StarsLedgerFlags, title, desc string) (domain.StarsBalance, error) {
	if amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	if _, err := s.ensureGranted(ctx, userID); err != nil {
		return domain.StarsBalance{}, err
	}
	return s.store.DebitFlags(ctx, userID, amount, reason, peer, int(s.now().Unix()), title, desc, flags)
}

// ListTransactionsByID 按公开交易 ID 批量读取本人流水（ByID RPC）。首读时惰性授予。
func (s *Service) ListTransactionsByID(ctx context.Context, userID int64, ids []string) ([]domain.StarsTransaction, error) {
	if userID <= 0 || len(ids) == 0 {
		return nil, nil
	}
	if _, err := s.ensureGranted(ctx, userID); err != nil {
		return nil, err
	}
	return s.store.ListTransactionsByID(ctx, userID, ids)
}

// RefundPaidMessages гасит проводки платных сообщений payer'а в пользу owner'а
// (account.toggleNoPaidMessagesException(refund_charged=true)).
func (s *Service) RefundPaidMessages(ctx context.Context, ownerUserID, payerUserID int64) (domain.PaidMessagesRefund, error) {
	if ownerUserID <= 0 || payerUserID <= 0 || ownerUserID == payerUserID {
		return domain.PaidMessagesRefund{}, domain.ErrStarsInvalidAmount
	}
	return s.store.RefundPaidMessages(ctx, ownerUserID, payerUserID, int(s.now().Unix()))
}

// PaidMessagesRevenue возвращает непогашенную (не refund'нутую) сумму платежей
// payer'а за сообщения в адрес peer'а (account.getPaidMessagesRevenue).
func (s *Service) PaidMessagesRevenue(ctx context.Context, payerUserID int64, peer domain.Peer) (int64, error) {
	if payerUserID <= 0 {
		return 0, nil
	}
	return s.store.PaidMessagesRevenue(ctx, payerUserID, peer)
}

// RefundablePaidMessagesRevenue возвращает сумму, доступную к возврату
// получателем платных сообщений (раунд 60): для приватных чатов — расчёт с
// ограничением по балансу получателя и кратности целым сообщениям, для
// monoforum — прежняя брутто-сумма.
func (s *Service) RefundablePaidMessagesRevenue(ctx context.Context, payerUserID int64, peer domain.Peer) (int64, error) {
	if payerUserID <= 0 || peer.ID <= 0 || peer.Type != domain.PeerTypeUser {
		return s.PaidMessagesRevenue(ctx, payerUserID, peer)
	}
	return s.store.RefundablePaidMessagesRevenue(ctx, peer.ID, payerUserID)
}

// ListTransactions 按方向与顺序做 keyset 分页，首读时惰性授予。
func (s *Service) ListTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
	query, err := domain.NormalizeStarsTransactionQuery(query)
	if err != nil {
		return domain.StarsTransactionPage{}, err
	}
	if _, err := s.ensureGranted(ctx, userID); err != nil {
		return domain.StarsTransactionPage{}, err
	}
	return s.store.ListTransactions(ctx, userID, query)
}

// IssuePurchaseForm persists a short-lived, exact checkout intent.
func (s *Service) IssuePurchaseForm(ctx context.Context, form domain.StarsPurchaseForm) (domain.StarsPurchaseForm, error) {
	if s.purchaseStore == nil || !validPurchaseForm(form) {
		return domain.StarsPurchaseForm{}, domain.ErrStarsPurchaseFormInvalid
	}
	return s.purchaseStore.IssueStarsPurchaseForm(ctx, form)
}

// Purchase settles one exact persisted form. Package validation remains at
// the RPC boundary as well, while the store revalidates the persisted tuple
// under lock before performing any write.
func (s *Service) Purchase(ctx context.Context, req domain.StarsPurchaseRequest) (domain.StarsPurchaseResult, error) {
	if s.purchaseStore == nil || req.FormID == 0 || req.Date <= 0 || !validPurchaseCommand(req.StarsPurchaseForm) {
		return domain.StarsPurchaseResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	return s.purchaseStore.PurchaseStars(ctx, req)
}

// GetGiveawayInfo resolves one launch card from the same aggregate that
// persisted it. date is supplied by the RPC clock for deterministic tests.
func (s *Service) GetGiveawayInfo(ctx context.Context, viewerUserID, channelID int64, messageID, date int) (domain.StarsGiveawayInfo, error) {
	reader, ok := s.purchaseStore.(store.StarsGiveawayStore)
	if !ok || viewerUserID <= 0 || channelID <= 0 || messageID <= 0 || date <= 0 {
		return domain.StarsGiveawayInfo{}, domain.ErrStarsPurchaseFormInvalid
	}
	return reader.GetStarsGiveawayInfo(ctx, viewerUserID, channelID, messageID, date)
}

// prepaidLaunchStore — необязательная возможность purchaseStore: атомарный
// запуск предоплаченных розыгрышей канала (postgres StarsPurchaseStore).
// Раунд 65: раньше rpc-обработчик payments.launchPrepaidGiveaway проверял
// эту возможность прямо на r.deps.Stars (appstars.Service) — прокси не было,
// проверка всегда падала и клиент получал 500 NOT_IMPLEMENTED: запуск
// предоплаченных розыгрышей (premium и звёзды) был сломан.
type prepaidLaunchStore interface {
	LaunchPrepaidStarsGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error)
	LaunchPrepaidPremiumGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error)
}

// LaunchPrepaidStarsGiveaway запускает предоплаченный звёздный розыгрыш
// канала (payments.launchPrepaidGiveaway, purpose inputStorePaymentStarsGiveaway).
func (s *Service) LaunchPrepaidStarsGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error) {
	launch, ok := s.prepaidLaunchCapability()
	if !ok {
		return domain.StarsPurchaseResult{}, domain.ErrPrepaidGiveawayUnavailable
	}
	return launch.LaunchPrepaidStarsGiveaway(ctx, launcherUserID, prepaid, giveaway, date)
}

// LaunchPrepaidPremiumGiveaway запускает предоплаченный подписочный
// розыгрыш канала (payments.launchPrepaidGiveaway, purpose
// inputStorePaymentPremiumGiveaway).
func (s *Service) LaunchPrepaidPremiumGiveaway(ctx context.Context, launcherUserID int64, prepaid domain.ChannelPrepaidGiveaway, giveaway domain.StarsGiveawayPurchase, date int) (domain.StarsPurchaseResult, error) {
	launch, ok := s.prepaidLaunchCapability()
	if !ok {
		return domain.StarsPurchaseResult{}, domain.ErrPrepaidGiveawayUnavailable
	}
	return launch.LaunchPrepaidPremiumGiveaway(ctx, launcherUserID, prepaid, giveaway, date)
}

func (s *Service) prepaidLaunchCapability() (prepaidLaunchStore, bool) {
	if s == nil || s.purchaseStore == nil {
		return nil, false
	}
	launch, ok := s.purchaseStore.(prepaidLaunchStore)
	return launch, ok
}

func validPurchaseForm(form domain.StarsPurchaseForm) bool {
	return validPurchaseCommand(form) && form.IssuedAt > 0 && form.ExpiresAt == form.IssuedAt+600
}

func validPurchaseCommand(form domain.StarsPurchaseForm) bool {
	if !form.Kind.Valid() || form.BuyerUserID <= 0 || form.Stars <= 0 || form.Amount <= 0 || form.Currency == "" {
		return false
	}
	switch form.Kind {
	case domain.StarsPurchaseTopup:
		return form.Giveaway == nil && form.RecipientUserID == 0 && ((form.SpendPurposePeer == domain.Peer{}) ||
			((form.SpendPurposePeer.Type == domain.PeerTypeUser || form.SpendPurposePeer.Type == domain.PeerTypeChannel) && form.SpendPurposePeer.ID > 0))
	case domain.StarsPurchaseGift:
		return form.Giveaway == nil && form.RecipientUserID > 0 && form.BuyerUserID != form.RecipientUserID && form.SpendPurposePeer == (domain.Peer{})
	case domain.StarsPurchaseGiveaway:
		g := form.Giveaway
		return form.RecipientUserID == 0 && form.SpendPurposePeer == (domain.Peer{}) && g != nil &&
			g.BoostPeer.Type == domain.PeerTypeChannel && g.BoostPeer.ID > 0 && g.RandomID != 0 &&
			g.UntilDate > 0 && g.Users > 0 && g.PerUserStars > 0 &&
			int64(g.Users) <= form.Stars/g.PerUserStars && int64(g.Users)*g.PerUserStars == form.Stars
	case domain.StarsPurchasePremiumGiveaway:
		g := form.Giveaway
		return form.RecipientUserID == 0 && form.SpendPurposePeer == (domain.Peer{}) && g != nil &&
			g.BoostPeer.Type == domain.PeerTypeChannel && g.BoostPeer.ID > 0 && g.RandomID != 0 &&
			g.UntilDate > 0 && g.Users > 0 && g.Months > 0
	default:
		return false
	}
}

// giveawayStore — факультативный фасет purchaseStore: полный жизненный цикл
// розыгрышей (запуск/итоги/предоплаченные слоты). Лёгкие фейки в тестах его
// не реализуют, поэтому RPC-слой типизирует deps.Stars лениво.
type giveawayStore interface {
	store.ChannelGiveawayStore
	IssueGiveawayLaunchForm(context.Context, domain.GiveawayLaunchForm) (domain.GiveawayLaunchForm, error)
	SettleGiveawayLaunchForm(context.Context, domain.GiveawayLaunchSettle) (domain.ChannelGiveaway, domain.SendChannelMessageResult, error)
	LaunchGiveaway(context.Context, domain.ChannelGiveaway) (domain.ChannelGiveaway, domain.SendChannelMessageResult, domain.SendChannelMessageResult, error)
	MarkPrepaidGiveawayCreditUsed(context.Context, int64, int64) error
}

func (s *Service) giveawayStoreOrNil() giveawayStore {
	if s == nil || s.purchaseStore == nil {
		return nil
	}
	facet, _ := s.purchaseStore.(giveawayStore)
	return facet
}

// IssueGiveawayLaunchForm сохраняет короткоживущую форму запуска
// Premium-розыгрыша (inputInvoicePremiumGiftCode + premium giveaway purpose).
func (s *Service) IssueGiveawayLaunchForm(ctx context.Context, form domain.GiveawayLaunchForm) (domain.GiveawayLaunchForm, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return domain.GiveawayLaunchForm{}, domain.ErrStarsPurchaseFormInvalid
	}
	return facet.IssueGiveawayLaunchForm(ctx, form)
}

// SettleGiveawayLaunchForm исполняет оплаченную форму запуска: публикует
// официальный запуск (launch → карточка) и создаёт кампанию.
func (s *Service) SettleGiveawayLaunchForm(ctx context.Context, req domain.GiveawayLaunchSettle) (domain.ChannelGiveaway, domain.SendChannelMessageResult, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	return facet.SettleGiveawayLaunchForm(ctx, req)
}

// LaunchGiveaway публикует запуск розыгрыша и создаёт кампанию без формы
// (предоплаченный запуск payments.launchPrepaidGiveaway).
func (s *Service) LaunchGiveaway(ctx context.Context, giveaway domain.ChannelGiveaway) (domain.ChannelGiveaway, domain.SendChannelMessageResult, domain.SendChannelMessageResult, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return domain.ChannelGiveaway{}, domain.SendChannelMessageResult{}, domain.SendChannelMessageResult{}, domain.ErrStarsPurchaseFormInvalid
	}
	return facet.LaunchGiveaway(ctx, giveaway)
}

// CompleteDueChannelGiveaways завершает истёкшие кампании канала (победители
// без ботов/админов, призы, результаты).
func (s *Service) CompleteDueChannelGiveaways(ctx context.Context, channelID int64, now int) ([]domain.ChannelGiveawayCompletion, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		// Фасет отсутствует (лёгкие сторы в тестах): завершение — no-op,
		// чтение состояния розыгрышей продолжает работать.
		return nil, nil
	}
	return facet.CompleteDueChannelGiveaways(ctx, channelID, now)
}

// CompleteDueStarsGiveaways завершает истёкшие звёздные кампании старого
// финансового агрегата (stars_giveaways). Раунд 67: прокси в Service — чтобы
// payments.getGiveawayInfo мог лениво публиковать результаты не только нового
// движка (channel_giveaways), но и предоплаченных/оплаченных кампаний без
// минутного ожидания воркера.
func (s *Service) CompleteDueStarsGiveaways(ctx context.Context, now, limit int) (int, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return 0, nil
	}
	draw, ok := facet.(interface {
		CompleteDueStarsGiveaways(context.Context, int, int) (int, error)
	})
	if !ok {
		return 0, nil
	}
	return draw.CompleteDueStarsGiveaways(ctx, now, limit)
}

// CompleteDuePremiumGiveaways завершает истёкшие Premium-кампании
// (premium_giveaways) — прокси для ленивого завершения в getGiveawayInfo.
func (s *Service) CompleteDuePremiumGiveaways(ctx context.Context, now, limit int) (int, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return 0, nil
	}
	draw, ok := facet.(interface {
		CompleteDuePremiumGiveaways(context.Context, int, int) (int, error)
	})
	if !ok {
		return 0, nil
	}
	return draw.CompleteDuePremiumGiveaways(ctx, now, limit)
}

// PrepaidGiveawayCredits возвращает предоплаченные слоты пользователя.
func (s *Service) PrepaidGiveawayCredits(ctx context.Context, userID int64) ([]domain.PrepaidGiveawayCredit, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return nil, domain.ErrStarsPurchaseFormInvalid
	}
	return facet.PrepaidGiveawayCredits(ctx, userID)
}

// ConsumePrepaidGiveawayCredit списывает предоплаченный слот.
func (s *Service) ConsumePrepaidGiveawayCredit(ctx context.Context, userID, creditID, campaignID int64, now int) (domain.PrepaidGiveawayCredit, error) {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return domain.PrepaidGiveawayCredit{}, domain.ErrStarsPurchaseFormInvalid
	}
	return facet.ConsumePrepaidGiveawayCredit(ctx, userID, creditID, campaignID, now)
}

// MarkPrepaidGiveawayCreditUsed связывает слот с кампанией.
func (s *Service) MarkPrepaidGiveawayCreditUsed(ctx context.Context, creditID, campaignID int64) error {
	facet := s.giveawayStoreOrNil()
	if facet == nil {
		return domain.ErrStarsPurchaseFormInvalid
	}
	return facet.MarkPrepaidGiveawayCreditUsed(ctx, creditID, campaignID)
}
