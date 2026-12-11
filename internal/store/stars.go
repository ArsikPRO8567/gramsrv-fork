package store

import (
	"context"

	"telesrv/internal/domain"
)

// StarsStore 持久化 Stars 本地账本：per-user 余额 + 交易流水。
// 借记/贷记/授予必须各自在单个事务内原子完成（余额与流水不漂移）。
type StarsStore interface {
	// GetBalance 返回账号当前余额；无行时返回零值（Balance 0, Granted false）。
	GetBalance(ctx context.Context, userID int64) (domain.StarsBalance, error)
	// EnsureGrant 幂等地应用一次起始授予：仅当从未授予时贷记 amount 并置 granted=true、
	// 写一条 grant 流水，全在单事务内完成。返回最新余额 + 本次是否实际授予。
	EnsureGrant(ctx context.Context, userID, amount int64, date int) (domain.StarsBalance, bool, error)
	// Credit 在单事务内为账号入账（amount>0）并写流水（amount=+x）；余额行不存在则创建。
	Credit(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (domain.StarsBalance, error)
	// Debit 在单事务内做 SELECT ... FOR UPDATE 充足性检查后扣款（amount>0），写流水（amount=-x）。
	// 余额不足返回 domain.ErrStarsInsufficient。
	Debit(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (domain.StarsBalance, error)
	// CreditFlags 贷记并携带官方投影属性（礼物载荷/退款标志）。
	CreditFlags(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string, flags domain.StarsLedgerFlags) (domain.StarsBalance, error)
	// DebitFlags 借记并携带官方投影属性（礼物载荷/退款标志）。
	DebitFlags(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string, flags domain.StarsLedgerFlags) (domain.StarsBalance, error)
	// ListTransactionsByID 按公开交易 ID 批量读取本人流水
	// （payments.getStarsTransactionsByID）；未知 ID 静默跳过。
	ListTransactionsByID(ctx context.Context, userID int64, ids []string) ([]domain.StarsTransaction, error)
	// ListTransactions 按方向与顺序做 keyset 分页，返回一页流水 + 当前余额。
	ListTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error)
	// RefundPaidMessages возвращает плательщику звёзды за ещё не возвращённые
	// платные сообщения (раунд 60): сумма ограничена нетто-остатком платежей и
	// текущим балансом получателя и кратна целым сообщениям; исходные проводки
	// НЕ изменяются — возврат создаёт новые парные записи (refunded=true) у
	// обеих сторон.
	RefundPaidMessages(ctx context.Context, ownerUserID, payerUserID int64, date int) (domain.PaidMessagesRefund, error)
	// PaidMessagesRevenue возвращает сумму непогашенных (не refund'нутых) платежей
	// payer'а за сообщения в адрес peer'а (user или канал-родитель monoforum).
	PaidMessagesRevenue(ctx context.Context, payerUserID int64, peer domain.Peer) (int64, error)
	// RefundablePaidMessagesRevenue возвращает сумму, доступную к возврату
	// получателем платных сообщений (account.getPaidMessagesRevenue, раунд 60):
	// тот же расчёт, что и в RefundPaidMessages, но без записи.
	RefundablePaidMessagesRevenue(ctx context.Context, ownerUserID, payerUserID int64) (int64, error)
}

// StarsPurchaseStore owns fiat self-topup, friend-gift and giveaway-launch
// aggregates. Successful settlement commits the affected ledger/message box
// atomically; exact form retries return the original receipt.
type StarsPurchaseStore interface {
	IssueStarsPurchaseForm(context.Context, domain.StarsPurchaseForm) (domain.StarsPurchaseForm, error)
	PurchaseStars(context.Context, domain.StarsPurchaseRequest) (domain.StarsPurchaseResult, error)
}

// StarsGiveawayStore exposes the viewer-specific state of launch cards without
// forcing lightweight purchase-store fakes to implement the read model.
type StarsGiveawayStore interface {
	GetStarsGiveawayInfo(context.Context, int64, int64, int, int) (domain.StarsGiveawayInfo, error)
}

// ChannelGiveawayStore — жизненный цикл розыгрышей обоих типов: запуск
// (кампания + две публикации), завершение (победители без ботов/админов,
// призы, результаты) и предоплаченные слоты (boostsStatus / launchPrepaid).
type ChannelGiveawayStore interface {
	CreateChannelGiveaway(ctx context.Context, giveaway domain.ChannelGiveaway) (domain.ChannelGiveaway, error)
	ChannelGiveawayByLaunchMessage(ctx context.Context, channelID int64, messageID int) (domain.ChannelGiveaway, bool, error)
	// CompleteDueChannelGiveaways завершает все истёкшие активные кампании
	// канала: выбирает победителей (боты/админы исключены), начисляет призы и
	// публикует результаты согласно WinnersVisible.
	CompleteDueChannelGiveaways(ctx context.Context, channelID int64, now int) ([]domain.ChannelGiveawayCompletion, error)
	// PrepaidGiveawayCredits — предоплаченные слоты пользователя; Grant
	// используется админкой, Consume — payments.launchPrepaidGiveaway.
	PrepaidGiveawayCredits(ctx context.Context, userID int64) ([]domain.PrepaidGiveawayCredit, error)
	GrantPrepaidGiveawayCredit(ctx context.Context, credit domain.PrepaidGiveawayCredit) (domain.PrepaidGiveawayCredit, error)
	ConsumePrepaidGiveawayCredit(ctx context.Context, userID, creditID, campaignID int64, now int) (domain.PrepaidGiveawayCredit, error)
}
