package store

import (
	"context"

	"telesrv/internal/domain"
)

// StarGiftStore 持久化礼物目录、不可变版本和 peer 收到的礼物实例。
type StarGiftStore interface {
	// Catalog 返回启用的当前目录快照，按 sort_order/gift_id 排序。
	Catalog(ctx context.Context) ([]domain.StarGift, error)
	// CatalogGift 只返回当前启用版本，供新购买校验。
	CatalogGift(ctx context.Context, giftID int64) (domain.StarGift, bool, error)
	// CatalogRevision 返回不可变历史版本，供已领取礼物投影。
	CatalogRevision(ctx context.Context, revisionID int64) (domain.StarGift, bool, error)
	// CreateCatalogRevision 创建新礼物或为既有礼物创建新版本，并原子切换当前版本。
	CreateCatalogRevision(ctx context.Context, write domain.StarGiftCatalogWrite) (domain.StarGiftCatalogEntry, error)
	// CreateCatalogBundle atomically switches the catalog revision and optional complete
	// collectible revision. It is the only write path used by official full imports.
	CreateCatalogBundle(ctx context.Context, write domain.StarGiftCatalogBundleWrite) (domain.StarGiftCatalogBundleResult, error)
	SetCatalogEnabled(ctx context.Context, giftID int64, enabled bool) (bool, error)
	SetCatalogSortOrder(ctx context.Context, giftID int64, sortOrder int) (bool, error)
	// UpdateCatalogSettings (раунд 30) публикует новую ревизию каталога без
	// обязательной загрузки новой анимации (документ копируется).
	UpdateCatalogSettings(ctx context.Context, write domain.StarGiftCatalogSettingsWrite) (domain.StarGiftCatalogEntry, error)
	// AnimationJSON 返回当前版本的规范化 Lottie JSON，供管理后台安全预览。
	AnimationJSON(ctx context.Context, giftID int64) ([]byte, bool, error)
	// AnimationPayload (раунд 37) — payload активной ревизии вместе с форматом
	// источника: Lottie/TGS несут JSON в payload; медиа-форматы (.webp/.webm/.png)
	// несут исходные байты в payload (memory-адаптер) либо objectKey блоба
	// (postgres; байты читает вызывающий через блоб-бэкенд).
	AnimationPayload(ctx context.Context, giftID int64) (payload []byte, format domain.StarGiftAnimationFormat, objectKey string, found bool, err error)
	// PublishCollectibleRevision validates and atomically publishes a new immutable attribute pool.
	PublishCollectibleRevision(ctx context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error)
	ActiveCollectibleRevision(ctx context.Context, giftID int64) (domain.StarGiftCollectibleRevision, bool, error)
	// CollectibleRevision (раунд 37) возвращает ревизию коллекции по id с
	// полными метаданными строк атрибутов (источник копирования/правки).
	CollectibleRevision(ctx context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error)
	// CollectibleRevisionSummaries (раунд 34/36) перечисляет ревизии коллекции
	// в лёгкой проекции: scope "slug"|"gift"|"all" (fallback раунда 36).
	CollectibleRevisionSummaries(ctx context.Context, giftID int64, slug string) ([]domain.StarGiftCollectibleRevisionSummary, string, error)
	// SetCollectibleSupplyTotal (раунд 34) правит лимит возможных улучшенных
	// подарков опубликованной ревизии коллекции (только повышение).
	SetCollectibleSupplyTotal(ctx context.Context, write domain.StarGiftCollectibleSupplyWrite) (domain.StarGiftCollectibleRevision, error)
	// ActiveCollectibleProjection omits heavyweight animation bodies from read-only client/admin
	// projections. samplePerKind=0 returns the complete attribute metadata; a positive value
	// returns at most that many randomly selected ordinary-upgrade attributes per kind.
	ActiveCollectibleProjection(ctx context.Context, giftID int64, samplePerKind int) (domain.StarGiftCollectibleRevision, bool, error)
	CollectibleAvailability(ctx context.Context, giftIDs []int64) (map[int64]domain.StarGiftCollectibleAvailability, error)
	CollectibleAnimationJSON(ctx context.Context, giftID int64, kind domain.StarGiftCollectibleAttributeKind, attributeID int64) ([]byte, bool, error)
	UniqueBySlug(ctx context.Context, slug string) (domain.UniqueStarGift, bool, error)
	UniqueByID(ctx context.Context, uniqueGiftID int64) (domain.UniqueStarGift, bool, error)
	UniqueByIDs(ctx context.Context, uniqueGiftIDs []int64) (map[int64]domain.UniqueStarGift, error)
	// ListUniqueByOwner returns active, locally owned collectibles in a bounded
	// stable order. Exported/burned/transferred gifts are deliberately excluded.
	ListUniqueByOwner(ctx context.Context, owner domain.Peer, limit int) ([]domain.UniqueStarGift, error)
	// ListUniqueThemeAvailable returns active collectibles owned or hosted by
	// the user with the theme_available flag set — candidates for message
	// palettes and chat themes (account.getUniqueGiftChatThemes).
	ListUniqueThemeAvailable(ctx context.Context, userID int64, limit int) ([]domain.UniqueStarGift, error)
	// SetUniqueGiftThemePeer records the peer a collectible is applied to as a
	// chat theme (starGiftUnique.theme_peer); uniqueGiftID<=0 clears any
	// previously themed gift for that peer.
	SetUniqueGiftThemePeer(ctx context.Context, uniqueGiftID int64, peer domain.Peer) error

	// Create 写一条收到的礼物实例，返回行 id；频道礼物未显式给 saved_id 时以该行 id 作为 saved_id。
	Create(ctx context.Context, gift domain.SavedStarGift) (int64, error)
	// ListByOwner 按 id DESC keyset 分页返回某 owner 未转换的礼物；excludeUnsaved 时只返展示在资料的。
	ListByOwner(ctx context.Context, owner domain.Peer, excludeUnsaved bool, offset string, limit int) (domain.SavedStarGiftPage, error)
	ListByOwnerFiltered(ctx context.Context, filter domain.SavedStarGiftFilter) (domain.SavedStarGiftPage, error)
	// GetByRef 按协议引用取礼物实例：用户用 msg_id，频道用 saved_id。
	GetByRef(ctx context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, bool, error)
	// ResolveUserMessageRef resolves only an explicit viewer-local service-message
	// alias. The returned ref retains the saved gift's authoritative user/channel
	// owner; callers must still authorize that owner.
	ResolveUserMessageRef(ctx context.Context, viewerUserID int64, msgID int) (domain.SavedStarGiftRef, bool, error)
	// ResolveSavedIDs resolves an ordered batch of protocol references without
	// per-gift round trips. Every ref must belong to owner and resolve to a live gift.
	ResolveSavedIDs(ctx context.Context, owner domain.Peer, refs []domain.SavedStarGiftRef) ([]int64, error)
	// CountByOwner 返回某 owner 展示在资料的礼物数（非转换、非隐藏），供 full.stargifts_count。
	CountByOwner(ctx context.Context, owner domain.Peer) (int, error)
	// SetUnsaved 切换礼物在资料的展示（saveStarGift）；返回是否命中一行。
	SetUnsaved(ctx context.Context, ref domain.SavedStarGiftRef, unsaved bool) (bool, error)
	// MarkConverted 幂等地把礼物标记为已转换（convertStarGift），返回该行供调用方据 ConvertStars
	// 入账；已转换返回 domain.ErrStarGiftAlreadyConverted，不存在返回 domain.ErrStarGiftNotFound。
	MarkConverted(ctx context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, error)
	// MarkDeleted 幂等地把礼物标记为已删除（payments.deleteStarGift 的基元路径，
	// для изолированных адаптеров без lifecycle-координатора）: безвозвратный
	// терминал 'deleted', звёзды не начисляются.
	MarkDeleted(ctx context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, error)

	ListCollections(ctx context.Context, owner domain.Peer) ([]domain.StarGiftCollection, error)
	CreateCollection(ctx context.Context, owner domain.Peer, title string, savedGiftIDs []int64) (domain.StarGiftCollection, error)
	UpdateCollection(ctx context.Context, owner domain.Peer, collectionID int, patch domain.StarGiftCollectionPatch) (domain.StarGiftCollection, error)
	DeleteCollection(ctx context.Context, owner domain.Peer, collectionID int) (bool, error)
	ReorderCollections(ctx context.Context, owner domain.Peer, collectionIDs []int) error
	SetPinned(ctx context.Context, owner domain.Peer, savedGiftIDs []int64) error
	// GetWhitelistInfo возвращает спроецированное состояние вайтлиста одного
	// подарка для зрителя (см. domain.GiftWhitelistInfo): без строки —
	// domain.NoWhitelist.
	GetWhitelistInfo(ctx context.Context, giftID, userID int64) (domain.GiftWhitelistInfo, error)
	// GetWhitelistInfos — батч-вариант для страниц с несколькими подарками;
	// подарки без строки отсутствуют в карте.
	GetWhitelistInfos(ctx context.Context, giftIDs []int64, userID int64) (map[int64]domain.GiftWhitelistInfo, error)
	BurnAuctionGifts(ctx context.Context, giftID int64, count int) error
}

// StarGiftUpgradeStore owns the aggregate transaction spanning Stars, the
// collectible issuance state, the saved gift terminal state and durable
// private service-message updates.
type StarGiftUpgradeStore interface {
	UpgradeStarGift(ctx context.Context, req domain.StarGiftUpgradeRequest) (domain.StarGiftUpgradeResult, error)
	StarGiftUpgradeReceipt(ctx context.Context, userID int64, commandKey string) (domain.StarGiftUpgradeReceipt, bool, error)
	GrantUniqueStarGift(ctx context.Context, req domain.AdminStarGiftGrant) (domain.AdminStarGiftGrantResult, error)
}

// StarGiftLifecycleStore owns transactions that span collectible ownership, listings,
// balances and service-message updates. Implementations must serialize on the saved/unique
// aggregate and return exact replays for command-key/random-id retries.
type StarGiftLifecycleStore interface {
	IssueStarGiftPurchaseForm(ctx context.Context, form domain.StarGiftPurchaseForm) (domain.StarGiftPurchaseForm, error)
	ValidateStarGiftPurchaseForm(ctx context.Context, req domain.StarGiftPurchaseRequest) error
	PurchaseStarGift(ctx context.Context, req domain.StarGiftPurchaseRequest) (domain.StarGiftPurchaseResult, error)
	ConvertStarGift(ctx context.Context, req domain.StarGiftConvertRequest) (domain.StarGiftConvertResult, error)
	// DeleteStarGift (layer 233) — безвозвратное удаление полученного обычного
	// подарка: терминал 'deleted' одной транзакцией со снятием с коллекций.
	DeleteStarGift(ctx context.Context, req domain.StarGiftDeleteRequest) (domain.StarGiftDeleteResult, error)
	// ToggleStarGiftSaved (раунд 42) — агрегат payments.saveStarGift:
	// unsaved/pinned_order агрегата и флаг saved во всех сервисных
	// сообщениях переписываются одной транзакцией.
	ToggleStarGiftSaved(ctx context.Context, req domain.StarGiftSavedToggleRequest) (domain.SavedStarGift, bool, error)
	ListResaleStarGifts(ctx context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error)
	UniqueStarGiftValueInfo(ctx context.Context, uniqueGiftID int64) (domain.StarGiftValueInfo, error)
	SetStarGiftListing(ctx context.Context, req domain.StarGiftListingRequest) (domain.UniqueStarGift, error)
	TransferStarGift(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error)
	PurchaseResaleStarGift(ctx context.Context, req domain.StarGiftResalePurchaseRequest) (domain.StarGiftTransferResult, error)
	SendStarGiftOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error)
	ResolveStarGiftOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error)
	ListCraftStarGifts(ctx context.Context, userID, giftID int64, offset string, limit int) (domain.SavedStarGiftPage, error)
	CraftStarGift(ctx context.Context, req domain.StarGiftCraftRequest) (domain.StarGiftCraftResult, error)
	StarGiftAuctionState(ctx context.Context, userID int64, giftID int64, slug string, now int) (domain.StarGiftAuction, error)
	// SetStarGiftAuctionSettings (раунд 34/36) — административная правка
	// рабочего состояния аукциона с пересчётом границ раундов.
	SetStarGiftAuctionSettings(ctx context.Context, write domain.StarGiftAuctionRuntimeWrite) (domain.StarGiftAuction, error)
	ActiveStarGiftAuctions(ctx context.Context, userID int64, now int) ([]domain.StarGiftAuction, error)
	StarGiftAuctionAcquired(ctx context.Context, userID, giftID int64) ([]domain.StarGiftAuctionAcquired, error)
	BidStarGiftAuction(ctx context.Context, req domain.StarGiftAuctionBidRequest) (domain.StarGiftAuction, domain.StarsBalance, error)
	PrepaidUpgradeTarget(ctx context.Context, owner domain.Peer, hash string) (domain.SavedStarGift, int64, error)
	PrepayStarGiftUpgrade(ctx context.Context, req domain.StarGiftPrepaidUpgradeRequest) (domain.StarGiftPrepaidUpgradeResult, error)
	DropStarGiftOriginalDetails(ctx context.Context, req domain.StarGiftDropOriginalDetailsRequest) (domain.StarGiftDropOriginalDetailsResult, error)
	SetStarGiftNotifications(ctx context.Context, userID, channelID int64, enabled bool) error
	StarGiftNotificationsEnabled(ctx context.Context, userID, channelID int64) (bool, error)
	RecordStarGiftWithdrawal(ctx context.Context, req domain.StarGiftWithdrawalRequest, provider, providerRequestID, url string, expiresAt int) (domain.StarGiftWithdrawal, error)
	ResolveStarGiftWithdrawal(ctx context.Context, providerRequestID string) (domain.StarGiftWithdrawal, bool, error)
	CompleteStarGiftWithdrawal(ctx context.Context, providerRequestID string, date int) (domain.StarGiftWithdrawal, error)
	TonBalance(ctx context.Context, userID int64) (int64, error)
	TonTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error)
	// TonTransactionsByID 按公开交易 ID 批量读取本人 TON 流水（未知 ID 跳过）。
	TonTransactionsByID(ctx context.Context, userID int64, ids []string) ([]domain.TonTransaction, error)
	// AdminCreditTon (раунд 54; раунд 55 возвращает публичный transaction_id
	// строки) — административная выдача TON (нанотоны) в пользовательский
	// леджер с опциональным комментарием транзакции.
	AdminCreditTon(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
	// AdminDebitTon (раунд 55) — списание TON (нанотоны) с пользовательского
	// леджера от имени 777000 (команды служебных аккаунтов, когда средства
	// идут со счёта выбранного отправителя). Остаток проверяется атомарно;
	// недостаток — domain.ErrStarsInsufficient.
	AdminDebitTon(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
	// AdminCreditChannelStars / AdminCreditChannelTon (раунд 54; раунд 55
	// возвращает transaction_id записанной строки) — выдача в канальный
	// (канал/мегагруппа) леджер соответствующей валюты.
	AdminCreditChannelStars(ctx context.Context, channelID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
	AdminCreditChannelTon(ctx context.Context, channelID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
	// EmojiStakeGame (раунд 55) — состояние игры «Emoji Stake» игрока с
	// ленивым созданием строки: первое чтение выдаёт свежий game_hash раунда
	// (клиент предъявляет его обратно в inputMediaStakeDice).
	EmojiStakeGame(ctx context.Context, userID int64, now int) (domain.EmojiStakeState, error)
	// EmojiStakeSettle (раунд 55) — атомарный раунд «Emoji Stake»: списание
	// ставки, зачисление выигрыша, ротация game_hash.
	EmojiStakeSettle(ctx context.Context, req domain.EmojiStakeSettle) (domain.EmojiStakeResult, error)
	ChannelStarsBalance(ctx context.Context, channelID int64) (int64, error)
	ChannelStarsTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error)
	// ChannelStarsTransactionsByID 按公开交易 ID 批量读取频道 Stars 流水。
	ChannelStarsTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.StarsTransaction, error)
	ChannelTonBalance(ctx context.Context, channelID int64) (int64, error)
	ChannelTonTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error)
	// ChannelTonTransactionsByID 按公开交易 ID 批量读取频道 TON 流水。
	ChannelTonTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.TonTransaction, error)
	// SweepStarGiftLifecycle advances time-driven offer/auction aggregates and
	// drains their durable notification/delivery outboxes in bounded batches.
	SweepStarGiftLifecycle(ctx context.Context, now, limit int) error
}
