package admin

import (
        "bytes"
        "compress/gzip"
        "context"
        "crypto/sha256"
        "encoding/hex"
        "encoding/json"
        "errors"
        "fmt"
        "hash/fnv"
        "io"
        "math"
        "net/http"
        "net/url"
        "reflect"
        "sort"
        "strconv"
        "strings"
        "time"

        "telesrv/internal/domain"
        "telesrv/internal/officialgifts"
)

const (
        ActionSetAccountFrozen        = "account.set_frozen"
        ActionGrantPremium            = "account.grant_premium"
        ActionRefundPremium           = "account.refund_premium"
        ActionUpsertPremiumPlan       = "premium.plan.upsert"
        ActionGrantStars              = "account.grant_stars"
        ActionSetVerified             = "account.set_verified"
        ActionSetUserFlags            = "account.set_flags"
        ActionSetSupport              = "account.set_support"
        ActionSetServiceAccount       = "account.set_service_account"
        // ActionSetFactchecker — раунд 64: переключение флага factchecker
        // (миграция 0214) — право управления факт-чеками постов каналов.
        ActionSetFactchecker          = "account.set_factchecker"
        ActionSetUsername             = "account.set_username"
        ActionSetProfile              = "account.set_profile"
        ActionSetPhone                = "account.set_phone"
        ActionSetLoginEmail           = "account.set_login_email"
        ActionSetAccountAvatar        = "account.set_avatar"
        ActionSetUserColor            = "account.set_color"
        ActionSetUserEmojiStatus      = "account.set_emoji_status"
        ActionSetChannelUsername      = "channel.set_username"
        ActionSetChannelSettings      = "channel.set_settings"
        ActionSetChannelColor         = "channel.set_color"
        ActionSetChannelEmojiStatus   = "channel.set_emoji_status"
        ActionSetChannelAvatar        = "channel.set_avatar"
        ActionSetChannelVerified      = "channel.set_verified"
        ActionSetChannelFlags         = "channel.set_flags"
        ActionRevokeSessions          = "account.revoke_sessions"
        ActionDeletePrivateMessages   = "messages.delete_private_messages"
        ActionDeletePrivateHistory    = "messages.delete_private_history"
        ActionImportStarGift          = "gifts.import"
        ActionImportOfficialStarGift  = "gifts.official.import"
        ActionPublishGiftCollectibles = "gifts.collectibles.publish"
        ActionSetStarGiftEnabled      = "gifts.set_enabled"
        ActionSetStarGiftSortOrder    = "gifts.set_sort_order"
        ActionUpdateStarGiftSettings  = "gifts.update_settings"
        ActionSetStarGiftAuction      = "gifts.set_auction_settings"
        // ActionSetStarGiftCollectibleSupply (раунд 34) — изменение лимита
        // возможных улучшенных подарков опубликованной ревизии коллекции.
        ActionSetStarGiftCollectibleSupply = "gifts.set_collectible_supply"
        ActionGiveGift                     = "gifts.give"
        ActionCreateBot                    = "bot.create"
        ActionCreateBroadcast              = "broadcast.create"
        ActionSetStickerSetArchived        = "stickers.set_archived"
        ActionSetStickerSetSortOrder       = "stickers.set_sort_order"
        ActionRenameStickerSet             = "stickers.rename"
        ActionDeleteStickerSet             = "stickers.delete"
        ActionCreateStickerSet             = "stickers.create"
        ActionAddStickerToSet              = "stickers.add_sticker"
        ActionRemoveStickerFromSet         = "stickers.remove_sticker"
        ActionCreateGifCatalogEntry        = "gif_catalog.create"
        ActionSetGifCatalogEnabled         = "gif_catalog.set_enabled"
        ActionSetGifCatalogSortOrder       = "gif_catalog.set_sort_order"
        ActionDeleteGifCatalogEntry        = "gif_catalog.delete"
        ActionDeleteBot                    = "bot.delete"
        ActionExportBotToken               = "bot.export_token"
        ActionSetBotPopularity             = "bot.set_popularity"
        // Collectible (Fragment-style) username lifecycle.
        ActionMintCollectibleUsername     = "usernames.collectible.mint"
        ActionTransferCollectibleUsername = "usernames.collectible.transfer"
        ActionRevokeCollectibleUsername   = "usernames.collectible.revoke"
        ActionDeleteCollectibleUsername   = "usernames.collectible.delete"
        ActionMintCollectiblePhone        = "phones.collectible.mint"
        ActionUpdateCollectiblePhonePrice = "phones.collectible.update_price"
        ActionTransferCollectiblePhone    = "phones.collectible.transfer"
        ActionRevokeCollectiblePhone      = "phones.collectible.revoke"
        ActionDeleteCollectiblePhone      = "phones.collectible.delete"
        // Composite account rating.
        ActionRecomputeAccountRating = "rating.recompute"
        ActionAdjustAccountRating    = "rating.adjust"
        // Official platform verification review. Claim/approve/reject act on one
        // application; revoke acts on a target, because clearing a badge is not a
        // decision on the application that granted it.
        ActionClaimVerification   = "verification.claim"
        ActionApproveVerification = "verification.approve"
        ActionRejectVerification  = "verification.reject"
        ActionRevokeVerification  = "verification.revoke"
        // Third-party bot verification (see botverification.go). A namespace of its own
        // on purpose: these actions write the verifier catalogue and the attributed
        // marks, never the platform checkmark, and the audit trail has to keep the two
        // mechanisms apart at a glance.
        ActionGrantBotVerifier          = "botverification.grant_verifier"
        ActionSetBotVerifierEnabled     = "botverification.set_verifier_enabled"
        ActionRevokeBotVerifier         = "botverification.revoke_verifier"
        ActionUpsertVerificationIcon    = "botverification.upsert_icon"
        ActionSetVerificationIconActive = "botverification.set_icon_active"
        ActionRevokeCustomVerification  = "botverification.revoke_mark"
        ActionApproveBotVerification    = "botverification.approve"
        ActionRejectBotVerification     = "botverification.reject"
        ActionRevokeBotVerification     = "botverification.revoke_request"

        maxCommandIDLength = 128
        maxActorLength     = 128
        maxReasonLength    = 1000
        maxHistoryBatches  = 100
        maxPremiumMonths   = 120
        maxStarsGrant      = 1_000_000_000
        // premiumPlanFallbackStarsPerMonth (раунд 56) — звёздная цена месяца подписки
        // для заголовка сервисного сообщения, когда план Premium недоступен
        // (минимальный дефолтный план каталога: 3 месяца = 750 звёзд).
        premiumPlanFallbackStarsPerMonth = 250
        // maxTonGrant (раунд 54) — потолок TON-выдачи в нанотонах (1e6 TON).
        maxTonGrant = 1_000_000_000_000_000
        // maxGrantCommentLength — потолок опционального комментария транзакции.
        maxGrantCommentLength    = 512
        maxFreezeAppealURLLength = 2048
        // maxAccountRatingAdjustment bounds one manual rating adjustment in either
        // direction. The domain only rejects a zero delta, so the operator-facing
        // bound lives here next to the other grant limits.
        maxAccountRatingAdjustment = 1_000_000_000
)

// Stable admin error codes for the collectible-username and account-rating
// subsystems. The panel switches on the code, so a command failure and a read
// failure describe the same condition with the same token instead of leaking a
// Go error string the UI would have to pattern-match.
const (
        CodeUsernameOccupied           = "USERNAME_OCCUPIED"
        CodeUsernameInvalid            = "USERNAME_INVALID"
        CodeUsernameNotCollectible     = "USERNAME_NOT_COLLECTIBLE"
        CodeCollectibleNotFound        = "COLLECTIBLE_NOT_FOUND"
        CodeCollectibleNotOwned        = "COLLECTIBLE_NOT_OWNED"
        CodeCollectibleBurned          = "COLLECTIBLE_BURNED"
        CodeCollectiblePeerLimit       = "COLLECTIBLE_PEER_LIMIT"
        CodeCollectibleCurrencyInvalid = "COLLECTIBLE_CURRENCY_INVALID"
        CodeCollectibleStateInvalid    = "COLLECTIBLE_STATE_INVALID"
        CodeRatingNotFound             = "RATING_NOT_FOUND"
        CodeRatingAdjustmentInvalid    = "RATING_ADJUSTMENT_INVALID"
        CodeRatingWeightsInvalid       = "RATING_WEIGHTS_INVALID"
        // Official platform verification review. CodeVerificationConflict is the lost
        // optimistic-locking race -- two reviewers deciding at once -- and is the one
        // the panel must render as "reload and look again" rather than as a bad
        // request.
        CodeVerificationNotFound            = "VERIFICATION_NOT_FOUND"
        CodeVerificationConflict            = "VERIFICATION_CONFLICT"
        CodeVerificationStatusInvalid       = "VERIFICATION_STATUS_INVALID"
        CodeVerificationReasonRequired      = "VERIFICATION_REASON_REQUIRED"
        CodeVerificationTargetInvalid       = "VERIFICATION_TARGET_INVALID"
        CodeVerificationTargetOccupied      = "VERIFICATION_TARGET_OCCUPIED"
        CodeVerificationTargetVerified      = "VERIFICATION_TARGET_ALREADY_VERIFIED"
        CodeVerificationTargetNotPublic     = "VERIFICATION_TARGET_NOT_PUBLIC"
        CodeVerificationTargetRestricted    = "VERIFICATION_TARGET_RESTRICTED"
        CodeVerificationTargetSystem        = "VERIFICATION_TARGET_SYSTEM"
        CodeVerificationNotOwner            = "VERIFICATION_NOT_OWNER"
        CodeVerificationUserTargetsDisabled = "VERIFICATION_USER_TARGETS_DISABLED"
        CodeVerificationInvalid             = "VERIFICATION_INVALID"
)

// Stable admin error codes for third-party bot verification (see
// botverification.go). They are a separate set from the official verification
// codes above: the two mechanisms own separate tables and fail for separate
// reasons, and the panel renders them in separate sections, so one shared token
// would land a message in the wrong place.
//
// CodeCustomVerificationConflict is the lost optimistic-locking race -- two
// operators deciding at once -- and is the one the panel must render as "reload
// and look again" rather than as a bad request.
const (
        CodeBotVerifierNotFound             = "BOTVERIFIER_NOT_FOUND"
        CodeBotVerifierForbidden            = "BOTVERIFIER_FORBIDDEN"
        CodeBotVerifierInvalid              = "BOTVERIFIER_INVALID"
        CodeBotVerifierBotNotFound          = "BOTVERIFIER_BOT_NOT_FOUND"
        CodeBotVerifierDescriptionForbidden = "BOTVERIFIER_DESCRIPTION_FORBIDDEN"

        CodeVerificationIconNotFound = "VERIFICATION_ICON_NOT_FOUND"
        CodeVerificationIconInactive = "VERIFICATION_ICON_INACTIVE"
        CodeVerificationIconInvalid  = "VERIFICATION_ICON_INVALID"

        CodeCustomVerificationNotFound        = "CUSTOM_VERIFICATION_NOT_FOUND"
        CodeCustomVerificationRequestNotFound = "CUSTOM_VERIFICATION_REQUEST_NOT_FOUND"
        CodeCustomVerificationRequestExists   = "CUSTOM_VERIFICATION_REQUEST_EXISTS"
        CodeCustomVerificationConflict        = "CUSTOM_VERIFICATION_CONFLICT"
        CodeCustomVerificationLimit           = "CUSTOM_VERIFICATION_LIMIT"
        CodeCustomVerificationStatusInvalid   = "CUSTOM_VERIFICATION_STATUS_INVALID"
        CodeCustomVerificationReasonRequired  = "CUSTOM_VERIFICATION_REASON_REQUIRED"
        CodeCustomVerificationTargetInvalid   = "CUSTOM_VERIFICATION_TARGET_INVALID"
        CodeCustomVerificationTargetSystem    = "CUSTOM_VERIFICATION_TARGET_SYSTEM"
        CodeCustomVerificationRateLimited     = "CUSTOM_VERIFICATION_RATE_LIMITED"
        CodeCustomVerificationInvalid         = "CUSTOM_VERIFICATION_INVALID"
)

type CommandRepository interface {
        BeginCommand(ctx context.Context, cmd domain.AdminCommand) (domain.AdminCommand, bool, error)
        FinishCommand(ctx context.Context, commandID string, status domain.AdminCommandStatus, resultJSON []byte, errorText string) (domain.AdminCommand, error)
}

type RestrictionStore interface {
        GetAccountFreeze(ctx context.Context, userID int64) (domain.AccountFreeze, bool, error)
        SetAccountFreeze(ctx context.Context, freeze domain.AccountFreeze) (domain.AccountFreeze, error)
}

type accountFreezeBatchStore interface {
        GetAccountFreezes(ctx context.Context, userIDs []int64) (map[int64]domain.AccountFreeze, error)
}

type accountFreezeNotificationStore interface {
        ClaimAccountFreezeNotifications(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]domain.AccountFreezeNotification, error)
        CompleteAccountFreezeNotification(ctx context.Context, id, version int64, now time.Time) error
}

type AuthService interface {
        ListAuthorizations(ctx context.Context, userID int64) ([]domain.Authorization, error)
        ResetAuthorization(ctx context.Context, userID, hash int64) (domain.Authorization, bool, error)
        ResetAuthorizations(ctx context.Context, userID int64, keepAuthKeyID [8]byte) ([]domain.Authorization, error)
}

type AuthKeyRevoker interface {
        RevokeAuthorizationAuthKey(ctx context.Context, authKeyID [8]byte, userID int64) error
}

type UsersService interface {
        AdminUser(ctx context.Context, userID int64) (domain.User, bool, error)
        GrantPremium(ctx context.Context, userID int64, months int) (domain.User, error)
        SetVerified(ctx context.Context, userID int64, verified bool) (domain.User, error)
        SetScamFake(ctx context.Context, userID int64, scam, fake bool) (domain.User, error)
        SetSupport(ctx context.Context, userID int64, support bool) (domain.User, error)
        SetServiceAccount(ctx context.Context, userID int64, service bool) error
        // Factchecker/SetFactchecker — раунд 64 (миграция 0214): чтение и
        // переключение флага фактчекера; ботам для управления факт-чеками
        // дополнительно нужен service_account (правило в users.CanEditFactChecks).
        Factchecker(ctx context.Context, userID int64) (bool, error)
        SetFactchecker(ctx context.Context, userID int64, factchecker bool) error
        UpdateUsername(ctx context.Context, userID int64, username string) (domain.User, error)
        UpdateColor(ctx context.Context, userID int64, forProfile bool, color domain.PeerColor) (domain.User, error)
        UpdateEmojiStatus(ctx context.Context, userID int64, status domain.UserEmojiStatus) (domain.User, error)
        UpdateProfile(ctx context.Context, userID int64, update domain.UserProfileUpdate) (domain.User, error)
        SetPhone(ctx context.Context, userID int64, phone string) (domain.User, error)
}

type AccountService interface {
        ValidLoginEmail(email string) bool
        SetLoginEmail(ctx context.Context, userID int64, email string) error
        ClearLoginEmail(ctx context.Context, userID int64) error
        LoginEmail(ctx context.Context, userID int64) (string, bool, error)
}

type StarsService interface {
        Credit(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, title, desc string) (domain.StarsBalance, error)
        // CreditWithTransactionID (раунд 55) — кредит с заранее заданным публичным
        // transaction_id: админ-выдача звёзд привязывает сервисное сообщение
        // messageActionGiftStars к строке леджера.
        CreditWithTransactionID(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, title, desc, transactionID string) (domain.StarsBalance, error)
}

// BalanceGrantService (раунд 54) — кредиты TON-пользовательского и
// канальных (Stars/TON) леджеров для административной выдачи. Реализуется
// app/stargifts.Service поверх StarGiftStore.
type BalanceGrantService interface {
        // Раунд 55: операции возвращают публичный transaction_id записанной строки —
        // сервисные сообщения ссылаются на реальную транзакцию леджера.
        AdminCreditTon(ctx context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
        AdminCreditChannelStars(ctx context.Context, channelID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
        AdminCreditChannelTon(ctx context.Context, channelID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error)
}

// ServiceAccountReader (раунд 55) — чтение флага service_account: отправителем
// «неизвестного пользователя» может быть только аккаунт с этим флагом.
// Реализуется store.UserStore через app/users.Service.
type ServiceAccountReader interface {
        ServiceAccount(ctx context.Context, userID int64) (bool, error)
}

// GiftMessageSender (раунд 54) — сервисные сообщения от 777000 получателю
// (пользователю или боту) о зачислении звёзд/TON. Реализуется app/messages.Service.
type GiftMessageSender interface {
        // Раунд 55: senderUserID — выбранный служебный аккаунт (777000 по умолчанию):
        // сообщение приходит в диалоге получателя с этим отправителем.
        // Раунд 58: выдача TON вернулась к messageActionGiftTon (формат продуктивного
        // сервера: заголовок с чисто фиат-ценой и карточка диаманта TON).
        SendSystemGiftStarsServiceMessage(ctx context.Context, senderUserID, recipientUserID int64, grantKey string, action domain.MessageGiftStarsAction, date int) error
        SendSystemGiftTonServiceMessage(ctx context.Context, senderUserID, recipientUserID int64, grantKey string, action domain.MessageGiftTonAction, date int) error
        SendSystemGiftPremiumServiceMessage(ctx context.Context, senderUserID, recipientUserID int64, grantKey string, action domain.MessageGiftPremiumAction, date int) error
        // Раунд 62: messageActionGiftCode — гифткод (/premium as_prize / is_giftcode,
        // а также настраиваемая выдача в админке).
        SendSystemGiftCodeServiceMessage(ctx context.Context, senderUserID, recipientUserID int64, grantKey string, action domain.MessageGiftCodeAction, date int) error
}

// ChannelGiftNotifier (раунд 54) — сервисное сообщение в чат канала/мегагруппы
// о зачислении звёзд/TON. Реализуется app/channels.Service.
type ChannelGiftNotifier interface {
        AppendGiftServiceMessage(ctx context.Context, channelID, senderUserID int64, date int, action domain.ChannelMessageAction) (domain.SendChannelMessageResult, error)
}

type BroadcastService interface {
        Preview(ctx context.Context, message string, mode domain.BroadcastTargetMode, selectedUserIDs []int64) (int64, error)
        Create(ctx context.Context, message string, mode domain.BroadcastTargetMode, selectedUserIDs []int64, createdBy string) (domain.Broadcast, error)
}

type PremiumService interface {
        Plan(ctx context.Context, months int) (domain.PremiumPlan, error)
        Catalog(ctx context.Context) ([]domain.PremiumPlan, error)
        UpsertPlan(ctx context.Context, req domain.PremiumPlanUpsertRequest) (domain.PremiumPlan, error)
        Entitlements(ctx context.Context, userID int64, limit int) ([]domain.PremiumEntitlement, error)
        Payment(ctx context.Context, paymentIntentID int64) (domain.PremiumPaymentDetails, bool, error)
        Grant(ctx context.Context, req domain.PremiumAdminGrantRequest) (domain.PremiumEntitlement, domain.User, error)
        Revoke(ctx context.Context, req domain.PremiumAdminRevokeRequest) (domain.User, error)
        Refund(ctx context.Context, req domain.PremiumRefundRequest) (domain.PremiumPurchaseResult, error)
        // Раунд 62: выпуск гифткода для настраиваемой выдачи premium
        // (as_giftcode/as_prize).
        CreateGiftCode(ctx context.Context, req domain.PremiumGiftCodeCreateRequest) (domain.PremiumGiftCode, error)
}

type StarsNotifier interface {
        NotifyStarsBalanceChanged(ctx context.Context, balance domain.StarsBalance) error
}

type UserNotifier interface {
        NotifyUserChanged(ctx context.Context, u domain.User) error
}

type UserModerationNotifier interface {
        NotifyUserModerationFlagsChanged(ctx context.Context, u domain.User) error
}

type AccountFreezeNotifier interface {
        NotifyAccountFreezeChanged(ctx context.Context, freeze domain.AccountFreeze) error
}

type ChannelsService interface {
        GetChannelByID(ctx context.Context, channelID int64) (domain.Channel, error)
        SetVerified(ctx context.Context, channelID int64, verified bool) (domain.Channel, error)
        SetScamFake(ctx context.Context, channelID int64, scam, fake bool) (domain.Channel, error)
        AdminSetSettings(ctx context.Context, channelID int64, patch domain.ChannelAdminSettings) (domain.Channel, error)
        AdminSetUsername(ctx context.Context, channelID int64, username string) (domain.Channel, error)
        AdminSetColor(ctx context.Context, channelID int64, forProfile bool, color domain.ChannelPeerColor) (domain.Channel, error)
        AdminSetEmojiStatus(ctx context.Context, channelID int64, status domain.ChannelEmojiStatus) (domain.Channel, error)
        AdminSetPhoto(ctx context.Context, channelID int64, photo domain.Photo) (domain.Channel, error)
}

// PrepaidGiveawayService — необязательная возможность канального хранилища:
// предоплаченные розыгрыши (раунд 60, prepaidGiveaway/prepaidStarsGiveaway).
type PrepaidGiveawayService interface {
        CreatePrepaidGiveaway(ctx context.Context, giveaway domain.ChannelPrepaidGiveaway) (domain.ChannelPrepaidGiveaway, error)
        ListPrepaidGiveaways(ctx context.Context, channelID int64, status domain.PrepaidGiveawayStatus, limit int) ([]domain.ChannelPrepaidGiveaway, error)
}

type ChannelNotifier interface {
        NotifyChannelChanged(ctx context.Context, ch domain.Channel) error
}

type MessagesService interface {
        GetMessages(ctx context.Context, userID int64, ids []int) (domain.MessageList, error)
        GetHistory(ctx context.Context, userID int64, filter domain.MessageFilter) (domain.MessageList, error)
        DeleteMessages(ctx context.Context, userID int64, req domain.DeleteMessagesRequest) (domain.DeleteMessagesResult, error)
        DeleteHistory(ctx context.Context, userID int64, req domain.DeleteHistoryRequest) (domain.DeleteMessagesResult, error)
}

type GiftsService interface {
        GiftByID(ctx context.Context, id int64) (domain.StarGift, bool, error)
        PrepareAnimation(fileName string, data []byte) (domain.StarGiftAnimation, error)
        PrepareOfficialAnimation(fileName string, data []byte) (domain.StarGiftAnimation, error)
        CreateCatalogRevision(ctx context.Context, write domain.StarGiftCatalogWrite) (domain.StarGiftCatalogEntry, error)
        CreateCatalogBundle(ctx context.Context, write domain.StarGiftCatalogBundleWrite) (domain.StarGiftCatalogBundleResult, error)
        UpdateCatalogSettings(ctx context.Context, write domain.StarGiftCatalogSettingsWrite) (domain.StarGiftCatalogEntry, error)
        SetStarGiftAuctionSettings(ctx context.Context, write domain.StarGiftAuctionRuntimeWrite) (domain.StarGiftAuction, error)
        SetCatalogEnabled(ctx context.Context, giftID int64, enabled bool) (bool, error)
        SetCatalogSortOrder(ctx context.Context, giftID int64, sortOrder int) (bool, error)
        AnimationJSON(ctx context.Context, giftID int64) ([]byte, bool, error)
        // AnimationMedia — payload анимации вместе с mime: Lottie отдаёт JSON,
        // медиа-форматы (.webp/.webm/.png, раунд 37) — исходные байты.
        AnimationMedia(ctx context.Context, giftID int64) (payload []byte, mime string, found bool, err error)
        CreateCollectibleRevision(ctx context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error)
        // ActiveCollectibleRevision (раунд 37) — активная ревизия подарка с полными
        // метаданными строк атрибутов: источник правки «на месте».
        ActiveCollectibleRevision(ctx context.Context, giftID int64) (domain.StarGiftCollectibleRevision, bool, error)
        CollectiblePreview(ctx context.Context, giftID int64) (domain.StarGiftUpgradePreview, bool, error)
        CollectibleRevision(ctx context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error)
        // SetCollectibleSupplyTotal (раунд 34) правит лимит возможных улучшенных
        // подарков опубликованной ревизии коллекции (supply каталога увеличен).
        SetCollectibleSupplyTotal(ctx context.Context, write domain.StarGiftCollectibleSupplyWrite) (domain.StarGiftCollectibleRevision, error)
        // CollectibleRevisionSummaries (раунд 34/36) перечисляет ревизии коллекции
        // для выбора источника копирования атрибутов блоками: непустой slug —
        // ревизии по slug_prefix И gift_id; пустые выборки — последние ревизии
        // всех коллекций (scope "slug"|"gift"|"all").
        CollectibleRevisionSummaries(ctx context.Context, giftID int64, slug string) ([]domain.StarGiftCollectibleRevisionSummary, string, error)
        CollectibleAnimationJSON(ctx context.Context, giftID int64, kind domain.StarGiftCollectibleAttributeKind, attributeID int64) ([]byte, bool, error)
}

type OfficialGiftsSource interface {
        List(ctx context.Context) ([]officialgifts.GiftSummary, error)
        Bundle(ctx context.Context, giftID int64, includeCollectible bool) (officialgifts.Bundle, error)
}

type AvatarResolver interface {
        CurrentProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind) (domain.Photo, bool, error)
        GetPhoto(ctx context.Context, id int64) (domain.Photo, bool, error)
        GetFile(ctx context.Context, req domain.FileDownloadRequest) (domain.FileChunk, bool, error)
        ValidateAvatarUpload(data []byte) bool
        CreateAvatarFromBytes(ctx context.Context, data []byte) (domain.Photo, error)
        SetCurrentProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, photoID int64, date int) (domain.Photo, bool, error)
}

// BotService creates bot accounts on behalf of the admin. It mirrors the
// owner-scoped /newbot flow: a bot is a users row (is_bot=true) plus a bots row
// owned by ownerUserID, and the returned token is shown once to the operator.
type BotService interface {
        CreateBot(ctx context.Context, ownerUserID int64, name, username string) (domain.User, string, error)
        DeleteBot(ctx context.Context, botUserID int64) (domain.User, error)
        AdminExportBotToken(ctx context.Context, botUserID int64) (string, error)
        // SetBotPopularity (раунд 56) — месячная аудитория и флаг популярности
        // бота (bots.getPopularAppBots). Возвращает версию строки для аудита.
        SetBotPopularity(ctx context.Context, botUserID int64, monthlyUsers int64, popular bool) (int, error)
}

// EmojiService renders custom-emoji document animations for the admin emoji
// browser (Lottie JSON, TGS transparently decompressed).
type EmojiService interface {
        DocumentAnimationJSON(ctx context.Context, documentID int64) ([]byte, bool, error)
}

// StickerSetsService is the admin-console management surface over sticker and
// custom-emoji packs. These methods deliberately do not require creator
// ownership, so seed-imported and operator-created packs can both be managed.
type StickerSetsService interface {
        AdminSetStickerSetArchived(ctx context.Context, setID int64, archived bool) (bool, error)
        AdminSetStickerSetSortOrder(ctx context.Context, setID int64, order int) (bool, error)
        AdminRenameStickerSet(ctx context.Context, setID int64, title string) (domain.StickerSet, error)
        AdminDeleteStickerSet(ctx context.Context, setID int64) (domain.StickerSetKind, error)
        ValidateStickerMaterialUpload(fileName string, data []byte) (mimeType string, ok bool)
        AdminUploadStickerMaterial(ctx context.Context, fileName string, data []byte) (domain.Document, error)
        AdminCreateStickerSet(ctx context.Context, req domain.CreateStickerSetRequest) (domain.StickerSet, []domain.Document, error)
        AdminAddStickerToSet(ctx context.Context, setID int64, item domain.StickerSetItemInput) (domain.StickerSet, []domain.Document, error)
        AdminRemoveStickerFromSet(ctx context.Context, setID int64, documentID int64) (domain.StickerSet, []domain.Document, error)
}

type GifCatalogService interface {
        ValidateGifUpload(fileName string, data []byte) (string, bool)
        AdminUploadGifMaterial(ctx context.Context, fileName string, data []byte) (domain.Document, error)
        AdminCreateGifCatalogEntry(ctx context.Context, title string, documentID int64) (domain.GifCatalogEntry, error)
        AdminListGifCatalog(ctx context.Context) ([]domain.GifCatalogEntry, error)
        AdminSetGifCatalogEnabled(ctx context.Context, id int64, enabled bool) (bool, error)
        AdminSetGifCatalogSortOrder(ctx context.Context, id int64, order int) (bool, error)
        AdminDeleteGifCatalogEntry(ctx context.Context, id int64) (bool, error)
        GetFile(ctx context.Context, req domain.FileDownloadRequest) (domain.FileChunk, bool, error)
}

type ModerationService interface {
        ListCases(ctx context.Context, filter domain.ModerationCaseFilter) ([]domain.ModerationCase, error)
        Case(ctx context.Context, caseID int64) (domain.ModerationCaseDetail, bool, error)
        Report(ctx context.Context, reportID int64) (domain.ModerationReport, bool, error)
        ClaimCase(ctx context.Context, caseID, expectedVersion int64, actor string, now time.Time) (domain.ModerationCase, error)
        DecideCase(ctx context.Context, request domain.ModerationDecisionRequest) (domain.ModerationCaseDetail, bool, error)
        SubmitAppeal(ctx context.Context, caseID, appellantUserID int64, text string, now time.Time) (domain.ModerationAppeal, bool, error)
        ReviewAppeal(ctx context.Context, request domain.ModerationDecisionRequest) (domain.ModerationCaseDetail, bool, error)
}

// CollectibleUsernamesService is the operator-facing slice of the collectible
// username use cases: the mint/transfer/revoke lifecycle plus the reads the
// admin panel explains an asset with. It is deliberately narrow -- the client
// facing toggle/reorder entry points stay out of the admin surface, because the
// editable slot and the row order belong to the peer, not to the operator.
type CollectibleUsernamesService interface {
        Mint(ctx context.Context, req domain.MintCollectibleUsernameRequest) (domain.CollectibleUsername, bool, error)
        Transfer(ctx context.Context, req domain.TransferCollectibleUsernameRequest) (domain.CollectibleUsername, bool, error)
        Revoke(ctx context.Context, req domain.RevokeCollectibleUsernameRequest) (domain.CollectibleUsername, bool, error)
        Delete(ctx context.Context, req domain.DeleteCollectibleUsernameRequest) (bool, error)
        Collectible(ctx context.Context, username string) (domain.CollectibleUsername, error)
        List(ctx context.Context, filter domain.CollectibleUsernameFilter) ([]domain.CollectibleUsername, error)
        Transfers(ctx context.Context, collectibleID int64, limit int) ([]domain.CollectibleUsernameTransfer, error)
}

type CollectiblePhonesService interface {
        MintCollectiblePhone(context.Context, domain.MintCollectiblePhoneRequest) (domain.CollectiblePhone, bool, error)
        UpdateCollectiblePhonePrice(context.Context, domain.UpdateCollectiblePhonePriceRequest) (domain.CollectiblePhone, bool, error)
        TransferCollectiblePhone(context.Context, domain.TransferCollectiblePhoneRequest) (domain.CollectiblePhone, bool, error)
        RevokeCollectiblePhone(context.Context, domain.RevokeCollectiblePhoneRequest) (domain.CollectiblePhone, bool, error)
        DeleteCollectiblePhone(context.Context, domain.DeleteCollectiblePhoneRequest) (bool, error)
        CollectiblePhone(context.Context, string) (domain.CollectiblePhone, error)
        CollectiblePhoneByID(context.Context, int64) (domain.CollectiblePhone, error)
        ListCollectiblePhones(context.Context, domain.CollectiblePhoneFilter) ([]domain.CollectiblePhone, error)
        CollectiblePhoneTransfers(context.Context, int64, int) ([]domain.CollectiblePhoneTransfer, error)
}

// collectibleUsernameByIDLookup is the optional by-identity read. Stores that
// expose it answer a detail request in one round trip; the keyset fallback in
// CollectibleUsernameByID keeps a service without it correct.
type collectibleUsernameByIDLookup interface {
        CollectibleUsernameByID(ctx context.Context, id int64) (domain.CollectibleUsername, error)
}

// AccountRatingService is the operator-facing slice of the composite account
// rating use cases: read the stored projection, force a recompute, adjust the
// manual component and page the ledger that explains a level.
type AccountRatingService interface {
        Rating(ctx context.Context, userID int64) (domain.AccountRating, error)
        Recompute(ctx context.Context, userID int64) (domain.AccountRating, error)
        Adjust(ctx context.Context, req domain.AdjustAccountRatingRequest) (domain.AccountRating, bool, error)
        List(ctx context.Context, filter domain.AccountRatingFilter) ([]domain.AccountRating, error)
        Events(ctx context.Context, userID int64, limit int) ([]domain.AccountRatingEvent, error)
}

// GiftGranter delivers a catalog gift to a recipient peer on behalf of a sender
// without charging Stars. Implemented by the RPC router, it reuses the standard
// gift-delivery path (service message for users, saved-gift + admin log for
// channels) so granted gifts are indistinguishable from paid ones.
type GiftGranter interface {
        AdminGrantStarGift(ctx context.Context, grant domain.AdminStarGiftGrant) error
}

type Dependencies struct {
        Commands               CommandRepository
        Restrictions           RestrictionStore
        Auth                   AuthService
        Revoker                AuthKeyRevoker
        Users                  UsersService
        Account                AccountService
        Photos                 AvatarResolver
        Stars                  StarsService
        Premium                PremiumService
        // Раунд 56: рабочие реквизиты карт и звёздные варианты (может быть nil).
        PaymentCards PaymentCardsService
        StarsNotifier          StarsNotifier
        UserNotifier           UserNotifier
        UserModerationNotifier UserModerationNotifier
        FreezeNotifier         AccountFreezeNotifier
        Channels               ChannelsService
        ChannelNotifier        ChannelNotifier
        Messages               MessagesService
        Gifts                  GiftsService
        GiftGranter            GiftGranter
        OfficialGifts          OfficialGiftsSource
        Bots                   BotService
        Broadcast              BroadcastService
        Emoji                  EmojiService
        StickerSets            StickerSetsService
        GifCatalog             GifCatalogService
        Moderation             ModerationService
        Usernames              CollectibleUsernamesService
        CollectiblePhones      CollectiblePhonesService
        Rating                 AccountRatingService
        Verification           VerificationService
        // BotVerification is the third-party mechanism, wired separately from
        // Verification: the two never read each other's state.
        BotVerification BotVerificationService
        // Раунд 54: выдача TON/звёзд в канальные леджеры + сервисные сообщения
        // 777000 о получении. Всё опционально: нил-депсы деградируют грант в
        // «поддержка не настроена» вместо паники.
        BalanceGrants BalanceGrantService
        GiftMessages  GiftMessageSender
        ChannelGifts  ChannelGiftNotifier
        // Раунд 55: чтение флага service_account для выбора отправителя
        // «неизвестного пользователя». Опционально; nil = отправителем может быть
        // только 777000.
        ServiceAccounts ServiceAccountReader
        Now             func() time.Time
}

type Service struct {
        commands               CommandRepository
        restrictions           RestrictionStore
        auth                   AuthService
        revoker                AuthKeyRevoker
        users                  UsersService
        account                AccountService
        photos                 AvatarResolver
        stars                  StarsService
        premium                PremiumService
        paymentCards           PaymentCardsService
        starsNotifier          StarsNotifier
        userNotifier           UserNotifier
        userModerationNotifier UserModerationNotifier
        freezeNotifier         AccountFreezeNotifier
        channels               ChannelsService
        channelNotifier        ChannelNotifier
        messages               MessagesService
        gifts                  GiftsService
        giftGranter            GiftGranter
        officialGifts          OfficialGiftsSource
        bots                   BotService
        broadcast              BroadcastService
        emoji                  EmojiService
        stickerSets            StickerSetsService
        gifCatalog             GifCatalogService
        moderation             ModerationService
        usernames              CollectibleUsernamesService
        collectiblePhones      CollectiblePhonesService
        rating                 AccountRatingService
        verification           VerificationService
        botVerification        BotVerificationService
        balanceGrants          BalanceGrantService
        giftMessages           GiftMessageSender
        channelGifts           ChannelGiftNotifier
        serviceAccounts        ServiceAccountReader
        now                    func() time.Time
}

func NewService(deps Dependencies) *Service {
        s := &Service{now: time.Now}
        return s.Configure(deps)
}

func (s *Service) Configure(deps Dependencies) *Service {
        if deps.Commands != nil {
                s.commands = deps.Commands
        }
        if deps.Restrictions != nil {
                s.restrictions = deps.Restrictions
        }
        if deps.Auth != nil {
                s.auth = deps.Auth
        }
        if deps.Revoker != nil {
                s.revoker = deps.Revoker
        }
        if deps.Users != nil {
                s.users = deps.Users
        }
        if deps.Account != nil {
                s.account = deps.Account
        }
        if deps.Photos != nil {
                s.photos = deps.Photos
        }
        if deps.Stars != nil {
                s.stars = deps.Stars
        }
        if deps.PaymentCards != nil {
                s.paymentCards = deps.PaymentCards
        }
        if deps.Premium != nil {
                s.premium = deps.Premium
        }
        if deps.StarsNotifier != nil {
                s.starsNotifier = deps.StarsNotifier
        }
        if deps.UserNotifier != nil {
                s.userNotifier = deps.UserNotifier
        }
        if deps.UserModerationNotifier != nil {
                s.userModerationNotifier = deps.UserModerationNotifier
        }
        if deps.FreezeNotifier != nil {
                s.freezeNotifier = deps.FreezeNotifier
        }
        if deps.Channels != nil {
                s.channels = deps.Channels
        }
        if deps.ChannelNotifier != nil {
                s.channelNotifier = deps.ChannelNotifier
        }
        if deps.Messages != nil {
                s.messages = deps.Messages
        }
        if deps.Gifts != nil {
                s.gifts = deps.Gifts
        }
        if deps.GiftGranter != nil {
                s.giftGranter = deps.GiftGranter
        }
        if deps.OfficialGifts != nil {
                s.officialGifts = deps.OfficialGifts
        }
        if deps.Bots != nil {
                s.bots = deps.Bots
        }
        if deps.Broadcast != nil {
                s.broadcast = deps.Broadcast
        }
        if deps.Emoji != nil {
                s.emoji = deps.Emoji
        }
        if deps.StickerSets != nil {
                s.stickerSets = deps.StickerSets
        }
        if deps.GifCatalog != nil {
                s.gifCatalog = deps.GifCatalog
        }
        if deps.Moderation != nil {
                s.moderation = deps.Moderation
        }
        if deps.Usernames != nil {
                s.usernames = deps.Usernames
        }
        if deps.CollectiblePhones != nil {
                s.collectiblePhones = deps.CollectiblePhones
        }
        if deps.Rating != nil {
                s.rating = deps.Rating
        }
        if deps.Verification != nil {
                s.verification = deps.Verification
        }
        if deps.BotVerification != nil {
                s.botVerification = deps.BotVerification
        }
        if deps.BalanceGrants != nil {
                s.balanceGrants = deps.BalanceGrants
        }
        if deps.GiftMessages != nil {
                s.giftMessages = deps.GiftMessages
        }
        if deps.ChannelGifts != nil {
                s.channelGifts = deps.ChannelGifts
        }
        if deps.ServiceAccounts != nil {
                s.serviceAccounts = deps.ServiceAccounts
        }
        if deps.Now != nil {
                s.now = deps.Now
        }
        if s.now == nil {
                s.now = time.Now
        }
        return s
}

func (s *Service) ModerationCases(ctx context.Context, filter domain.ModerationCaseFilter) ([]domain.ModerationCase, error) {
        if s == nil || s.moderation == nil {
                return nil, fmt.Errorf("moderation dependency is not configured")
        }
        return s.moderation.ListCases(ctx, filter)
}

func (s *Service) ModerationCase(ctx context.Context, caseID int64) (domain.ModerationCaseDetail, bool, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationCaseDetail{}, false, fmt.Errorf("moderation dependency is not configured")
        }
        return s.moderation.Case(ctx, caseID)
}

func (s *Service) ModerationReport(ctx context.Context, reportID int64) (domain.ModerationReport, bool, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationReport{}, false, fmt.Errorf("moderation dependency is not configured")
        }
        return s.moderation.Report(ctx, reportID)
}

func (s *Service) ClaimModerationCase(ctx context.Context, caseID, expectedVersion int64, actor string) (domain.ModerationCase, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationCase{}, fmt.Errorf("moderation dependency is not configured")
        }
        return s.moderation.ClaimCase(ctx, caseID, expectedVersion, actor, s.now().UTC())
}

func (s *Service) DecideModerationCase(ctx context.Context, request domain.ModerationDecisionRequest) (domain.ModerationCaseDetail, bool, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationCaseDetail{}, false, fmt.Errorf("moderation dependency is not configured")
        }
        if request.CreatedAt.IsZero() {
                request.CreatedAt = s.now().UTC()
        }
        return s.moderation.DecideCase(ctx, request)
}

func (s *Service) SubmitModerationAppeal(ctx context.Context, caseID, appellantUserID int64, text string) (domain.ModerationAppeal, bool, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationAppeal{}, false, fmt.Errorf("moderation dependency is not configured")
        }
        return s.moderation.SubmitAppeal(ctx, caseID, appellantUserID, text, s.now().UTC())
}

func (s *Service) ReviewModerationAppeal(ctx context.Context, request domain.ModerationDecisionRequest) (domain.ModerationCaseDetail, bool, error) {
        if s == nil || s.moderation == nil {
                return domain.ModerationCaseDetail{}, false, fmt.Errorf("moderation dependency is not configured")
        }
        if request.CreatedAt.IsZero() {
                request.CreatedAt = s.now().UTC()
        }
        return s.moderation.ReviewAppeal(ctx, request)
}

// CollectibleUsernames is the admin listing read. The filter is passed through
// unchanged: the use-case layer owns normalisation and the page bound, so the
// admin API and the RPC edge page the registry identically.
func (s *Service) CollectibleUsernames(ctx context.Context, filter domain.CollectibleUsernameFilter) ([]domain.CollectibleUsername, error) {
        if s == nil || s.usernames == nil {
                return nil, fmt.Errorf("collectible username dependency is not configured")
        }
        return s.usernames.List(ctx, filter)
}

// CollectibleUsername resolves one asset by name.
func (s *Service) CollectibleUsername(ctx context.Context, username string) (domain.CollectibleUsername, error) {
        if s == nil || s.usernames == nil {
                return domain.CollectibleUsername{}, fmt.Errorf("collectible username dependency is not configured")
        }
        return s.usernames.Collectible(ctx, username)
}

// CollectibleUsernameByID resolves one asset by identity, which is how the admin
// panel links a row to its detail view.
//
// A service exposing the direct by-identity read is used as-is. Otherwise the
// bounded keyset listing answers it: the listing is ordered by descending id, so
// the single row taken before id+1 is the asset itself whenever it exists, and
// any other id proves the asset is gone.
func (s *Service) CollectibleUsernameByID(ctx context.Context, id int64) (domain.CollectibleUsername, error) {
        if s == nil || s.usernames == nil {
                return domain.CollectibleUsername{}, fmt.Errorf("collectible username dependency is not configured")
        }
        if id <= 0 {
                return domain.CollectibleUsername{}, domain.ErrCollectibleUsernameNotFound
        }
        if lookup, ok := s.usernames.(collectibleUsernameByIDLookup); ok {
                return lookup.CollectibleUsernameByID(ctx, id)
        }
        before := int64(0)
        if id < math.MaxInt64 {
                before = id + 1
        }
        items, err := s.usernames.List(ctx, domain.CollectibleUsernameFilter{BeforeID: before, Limit: 1})
        if err != nil {
                return domain.CollectibleUsername{}, err
        }
        if len(items) == 0 || items[0].ID != id {
                return domain.CollectibleUsername{}, domain.ErrCollectibleUsernameNotFound
        }
        return items[0], nil
}

// CollectibleUsernameTransfers returns one asset's provenance log, newest first.
func (s *Service) CollectibleUsernameTransfers(ctx context.Context, collectibleID int64, limit int) ([]domain.CollectibleUsernameTransfer, error) {
        if s == nil || s.usernames == nil {
                return nil, fmt.Errorf("collectible username dependency is not configured")
        }
        return s.usernames.Transfers(ctx, collectibleID, limit)
}

// AccountRating returns one user's stored composite rating projection.
func (s *Service) AccountRating(ctx context.Context, userID int64) (domain.AccountRating, error) {
        if s == nil || s.rating == nil {
                return domain.AccountRating{}, fmt.Errorf("account rating dependency is not configured")
        }
        return s.rating.Rating(ctx, userID)
}

// AccountRatings is the admin leaderboard read.
func (s *Service) AccountRatings(ctx context.Context, filter domain.AccountRatingFilter) ([]domain.AccountRating, error) {
        if s == nil || s.rating == nil {
                return nil, fmt.Errorf("account rating dependency is not configured")
        }
        return s.rating.List(ctx, filter)
}

// AccountRatingEvents returns the contribution ledger that explains a level.
func (s *Service) AccountRatingEvents(ctx context.Context, userID int64, limit int) ([]domain.AccountRatingEvent, error) {
        if s == nil || s.rating == nil {
                return nil, fmt.Errorf("account rating dependency is not configured")
        }
        return s.rating.Events(ctx, userID, limit)
}

type CommandMeta struct {
        CommandID string `json:"command_id"`
        Actor     string `json:"actor"`
        Reason    string `json:"reason"`
        DryRun    bool   `json:"dry_run"`
}

type CommandResult struct {
        CommandID       string         `json:"command_id"`
        Action          string         `json:"action"`
        Status          string         `json:"status"`
        AlreadyExecuted bool           `json:"already_executed"`
        DryRun          bool           `json:"dry_run"`
        TargetUserID    int64          `json:"target_user_id,omitempty"`
        TargetPeer      domain.Peer    `json:"target_peer,omitempty"`
        Message         string         `json:"message"`
        Details         map[string]any `json:"details,omitempty"`
        Error           string         `json:"error,omitempty"`
        // transientDetails are returned to the initiating caller only. They are
        // deliberately excluded from JSON so credentials can never enter command
        // replay or audit storage.
        transientDetails map[string]any
}

// StarGiftWhitelistSettings — блок настроек вайтлиста в запросах импорта
// подарков (раунд 31). nil в запросе = блок не задан, существующая строка
// gift_whitelists (в т.ч. созданная вручную через psql) не трогается.
type StarGiftWhitelistSettings struct {
        AllowedBuyers    []string `json:"allowed_buyers"`
        Hidden           bool     `json:"hidden"`
        Numbered         bool     `json:"numbered"`
        DisallowUpgrades bool     `json:"disallow_upgrades"`
        DisallowResell   bool     `json:"disallow_resell"`
        Apply            bool     `json:"apply"`
}

type ImportStarGiftRequest struct {
        CommandMeta
        GiftID       int64  `json:"gift_id,omitempty"`
        Title        string `json:"title"`
        Stars        int64  `json:"stars"`
        ConvertStars int64  `json:"convert_stars"`
        Enabled      bool   `json:"enabled"`
        SortOrder    int    `json:"sort_order"`
        FileName     string `json:"file_name"`
        ContentSHA   string `json:"content_sha256"`
        Data         []byte `json:"-"`
        // Настройки выпуска (раунд 31): количество, «кем выпущено»,
        // лимит-на-пользователя, birthday, премиум, дата разблокировки покупки.
        // nil = настройка не передана (для загрузки своего подарка эквивалентно нулю).
        AvailabilityTotal   *int   `json:"availability_total,omitempty"`
        AvailabilityRemains *int   `json:"availability_remains,omitempty"`
        ReleasedByType      string `json:"released_by_type,omitempty"`
        ReleasedByID        int64  `json:"released_by_id,string,omitempty"`
        PerUserTotal        *int   `json:"per_user_total,omitempty"`
        Birthday            *bool  `json:"birthday,omitempty"`
        RequirePremium      *bool  `json:"require_premium,omitempty"`
        LockedUntilDate     *int   `json:"locked_until_date,omitempty"`
        // Настройки аукциона (раунд 32): включение, slug, подарков на раунд,
        // старт. nil/пустые = значения write по умолчанию (не аукцион); для
        // включённого аукциона все три поля обязательны (зеркало констрейнта).
        Auction          *bool                      `json:"auction,omitempty"`
        AuctionSlug      string                     `json:"auction_slug,omitempty"`
        GiftsPerRound    *int                       `json:"gifts_per_round,omitempty"`
        AuctionStartDate *int                       `json:"auction_start_date,omitempty"`
        Whitelist        *StarGiftWhitelistSettings `json:"whitelist,omitempty"`
}

type ImportOfficialStarGiftRequest struct {
        CommandMeta
        SourceGiftID       string   `json:"source_gift_id"`
        GiftID             int64    `json:"gift_id,omitempty"`
        Title              string   `json:"title"`
        Stars              int64    `json:"stars"`
        ConvertStars       int64    `json:"convert_stars"`
        Enabled            bool     `json:"enabled"`
        SortOrder          int      `json:"sort_order"`
        IncludeCollectible bool     `json:"include_collectible"`
        UpgradeStars       int64    `json:"upgrade_stars,omitempty"`
        SupplyTotal        int      `json:"supply_total,omitempty"`
        SlugPrefix         string   `json:"slug_prefix,omitempty"`
        ManifestSHA256     string   `json:"manifest_sha256,omitempty"`
        AssetSHA256        []string `json:"asset_sha256,omitempty"`
        // Настройки выпуска (раунд 31): как в ImportStarGiftRequest, но для импорта
        // из снимка; nil = не задано в запросе — сохраняются значения снимка
        // (поведение до раунда 31), не-nil — значение, выбранное администратором.
        AvailabilityTotal   *int   `json:"availability_total,omitempty"`
        AvailabilityRemains *int   `json:"availability_remains,omitempty"`
        ReleasedByType      string `json:"released_by_type,omitempty"`
        ReleasedByID        int64  `json:"released_by_id,string,omitempty"`
        PerUserTotal        *int   `json:"per_user_total,omitempty"`
        Birthday            *bool  `json:"birthday,omitempty"`
        RequirePremium      *bool  `json:"require_premium,omitempty"`
        LockedUntilDate     *int   `json:"locked_until_date,omitempty"`
        // Настройки аукциона (раунд 32): nil/пустые = значения снимка,
        // не-nil — значение, выбранное администратором.
        Auction          *bool                      `json:"auction,omitempty"`
        AuctionSlug      string                     `json:"auction_slug,omitempty"`
        GiftsPerRound    *int                       `json:"gifts_per_round,omitempty"`
        AuctionStartDate *int                       `json:"auction_start_date,omitempty"`
        Whitelist        *StarGiftWhitelistSettings `json:"whitelist,omitempty"`
}

// UpdateStarGiftSettingsRequest — редактирование ВСЕХ параметров существующего
// подарка без загрузки новой анимации (раунд 32). Создаёт новую ревизию с
// скопированной анимацией; вайтлист nil — не трогать.
type UpdateStarGiftSettingsRequest struct {
        CommandMeta
        GiftID              int64                      `json:"gift_id,string"`
        Title               string                     `json:"title"`
        Stars               int64                      `json:"stars"`
        ConvertStars        int64                      `json:"convert_stars"`
        Enabled             bool                       `json:"enabled"`
        SortOrder           int                        `json:"sort_order"`
        AvailabilityTotal   *int                       `json:"availability_total,omitempty"`
        AvailabilityRemains *int                       `json:"availability_remains,omitempty"`
        ReleasedByType      string                     `json:"released_by_type,omitempty"`
        ReleasedByID        int64                      `json:"released_by_id,string,omitempty"`
        PerUserTotal        *int                       `json:"per_user_total,omitempty"`
        Birthday            *bool                      `json:"birthday,omitempty"`
        RequirePremium      *bool                      `json:"require_premium,omitempty"`
        LockedUntilDate     *int                       `json:"locked_until_date,omitempty"`
        Auction             *bool                      `json:"auction,omitempty"`
        AuctionSlug         string                     `json:"auction_slug,omitempty"`
        GiftsPerRound       *int                       `json:"gifts_per_round,omitempty"`
        AuctionStartDate    *int                       `json:"auction_start_date,omitempty"`
        Whitelist           *StarGiftWhitelistSettings `json:"whitelist,omitempty"`
        // Раунд 34: опциональная замена анимации при редактировании (multipart
        // поле "file"). Данные пусты — команда меняет только настройки, анимация
        // копируется из активной ревизии.
        FileName string `json:"file_name,omitempty"`
        Data     []byte `json:"-"`
}

// SetStarGiftAuctionSettingsRequest — настройки РАБОЧЕГО аукциона
// (star_gift_auctions): длительности раундов, режим повышения ставки,
// продления, минимум, границы и статус. nil-поля = не менять; JSON-поля:
// "" = не менять, "null" = сбросить, иначе валидный JSON.
type SetStarGiftAuctionSettingsRequest struct {
        CommandMeta
        GiftID             int64  `json:"gift_id,string"`
        RoundDuration      *int   `json:"round_duration,omitempty"`
        RoundDurationsJSON string `json:"round_durations,omitempty"`
        RaiseMinBid        *bool  `json:"raise_min_bid,omitempty"`
        RoundExtendsJSON   string `json:"round_extends,omitempty"`
        MinBidAmount       *int64 `json:"min_bid_amount,omitempty"`
        StartDate          *int   `json:"start_date,omitempty"`
        EndDate            *int   `json:"end_date,omitempty"`
        // TotalRounds (раунд 35) — количество раундов аукциона: явное значение
        // замещает выведенное из supply/gifts_per_round; nil = не менять.
        // GiftsLeft / LastGiftNum (раунд 36) — остаток подарков и последний
        // выпущенный номер (для перезапуска аукциона).
        TotalRounds *int   `json:"total_rounds,omitempty"`
        GiftsLeft   *int   `json:"gifts_left,omitempty"`
        LastGiftNum *int   `json:"last_gift_num,omitempty"`
        Status      string `json:"status,omitempty"`
}

type SetStarGiftEnabledRequest struct {
        CommandMeta
        GiftID  int64 `json:"gift_id"`
        Enabled bool  `json:"enabled"`
}

// SetStarGiftCollectibleSupplyRequest (раунд 34) — изменить лимит возможных
// улучшенных подарков опубликованной ревизии коллекции. Нужен, когда supply
// каталога увеличен: апгрейд блокируется при issued >= supply_total. Лимит
// можно только повысить (или оставить равным).
type SetStarGiftCollectibleSupplyRequest struct {
        CommandMeta
        GiftID      int64 `json:"gift_id,string"`
        SupplyTotal int   `json:"supply_total"`
}

type SetStarGiftSortOrderRequest struct {
        CommandMeta
        GiftID    int64 `json:"gift_id"`
        SortOrder int   `json:"sort_order"`
}

// GiveGiftRequest grants a catalog gift to a recipient (user or channel) from
// the official system account 777000 at no charge.
// Exactly one of UserID / ChannelID identifies the recipient.
type GiveGiftRequest struct {
        CommandMeta
        SenderUserID        int64  `json:"sender_user_id"`
        UserID              int64  `json:"user_id"`
        ChannelID           int64  `json:"channel_id"`
        GiftID              int64  `json:"gift_id"`
        HideName            bool   `json:"hide_name"`
        Message             string `json:"message"`
        Upgrade             bool   `json:"upgrade"`
        ModelAttributeID    int64  `json:"model_attribute_id"`
        PatternAttributeID  int64  `json:"pattern_attribute_id"`
        BackdropAttributeID int64  `json:"backdrop_attribute_id"`
}

type StarGiftCollectibleAnimationUpload struct {
        Name           string `json:"name"`
        RarityPermille int    `json:"rarity_permille"`
        SortOrder      int    `json:"sort_order"`
        FileKey        string `json:"file_key"`
        FileName       string `json:"file_name,omitempty"`
        ContentSHA     string `json:"content_sha256,omitempty"`
        // Раунд 33: крафтовые модели — именованная редкость вместо permille.
        // rarity_kind ∈ permille|uncommon|rare|epic|legendary; для не-permille
        // значение rarity_permille игнорируется (в БД NULL), атрибут помечается
        // crafted=true (модели только — констрейнт star_gift_collectible_model_rarity_check).
        RarityKind string `json:"rarity_kind,omitempty"`
        // Раунд 33: копия из другой ревизии — атрибут ссылается на существующий
        // документ (файл не загружается); метаданные анимации берутся из исходной
        // ревизии copy_from_revision_id.
        CopyDocumentID int64 `json:"copy_document_id,string,omitempty"`
        // Раунд 34: своя ревизия-источник для каждой записи — копирование блоками
        // (модели/фоны/узоры) из РАЗНЫХ ревизий в одной команде; 0 = общий
        // req.CopyFromRevisionID.
        CopyFromRevisionID int64 `json:"copy_from_revision_id,string,omitempty"`
        // Раунд 37: правка существующей строки атрибута активной ревизии этого
        // подарка («на месте»). >0 — строка ОБНОВЛЯЕТСЯ (id и ссылки выпущенных
        // подарков сохраняются); файл опционален: без файла анимация остаётся
        // прежней. 0 = новая строка (INSERT).
        AttributeID int64  `json:"attribute_id,string,omitempty"`
        Data        []byte `json:"-"`
}

type StarGiftCollectibleBackdropInput struct {
        Name           string `json:"name"`
        BackdropID     int    `json:"backdrop_id"`
        CenterColor    int    `json:"center_color"`
        EdgeColor      int    `json:"edge_color"`
        PatternColor   int    `json:"pattern_color"`
        TextColor      int    `json:"text_color"`
        RarityPermille int    `json:"rarity_permille"`
        SortOrder      int    `json:"sort_order"`
        // Раунд 37: правка существующей строки фона активной ревизии; 0 = новая.
        AttributeID int64 `json:"attribute_id,string,omitempty"`
}

type PublishStarGiftCollectiblesRequest struct {
        CommandMeta
        GiftID       int64                                `json:"gift_id"`
        UpgradeStars int64                                `json:"upgrade_stars"`
        SupplyTotal  int                                  `json:"supply_total"`
        SlugPrefix   string                               `json:"slug_prefix"`
        Models       []StarGiftCollectibleAnimationUpload `json:"models"`
        Patterns     []StarGiftCollectibleAnimationUpload `json:"patterns"`
        Backdrops    []StarGiftCollectibleBackdropInput   `json:"backdrops"`
        // Раунд 33: ревизия-источник копирования атрибутов (любой подарок, любой
        // статус); 0 = копирование не используется, все анимации загружаются файлами.
        CopyFromRevisionID int64 `json:"copy_from_revision_id,string,omitempty"`
}

type SetAccountFrozenRequest struct {
        CommandMeta
        UserID    int64     `json:"user_id"`
        Frozen    bool      `json:"frozen"`
        Until     time.Time `json:"freeze_until,omitempty"`
        AppealURL string    `json:"freeze_appeal_url,omitempty"`
}

type GrantPremiumRequest struct {
        CommandMeta
        UserID int64 `json:"user_id"`
        Months int   `json:"months"`
        // Раунд 62: настраиваемая выдача — отправитель и получатель сервисного
        // сообщения/выдачи, режимы гифткода и приза (подписка по-прежнему
        // прибавляется к действующей — GrantPremiumEntitlement стартует от
        // max(now, premium_expires_at)).
        // Раунд 64: типы пиров строк «от» и «для» ("user"/"channel") — пиры
        // переносятся в данные гифткода (checkedGiftCode from_id/to_id); канал в
        // поле «от» допустим только для гифткода (as_giftcode/as_prize).
        RecipientUserID int64  `json:"recipient_user_id,omitempty"` // 0 = UserID
        SenderUserID    int64  `json:"sender_user_id,omitempty"`    // 0 = 777000
        RecipientPeer   string `json:"recipient_peer_type,omitempty"`
        SenderPeer      string `json:"sender_peer_type,omitempty"`
        AsGiftcode      bool   `json:"as_giftcode,omitempty"`
        AsPrize         bool   `json:"as_prize,omitempty"`
}

type RefundPremiumRequest struct {
        CommandMeta
        PaymentIntentID int64 `json:"payment_intent_id"`
}

type UpsertPremiumPlanRequest struct {
        CommandMeta
        Months          int    `json:"months"`
        DurationDays    int    `json:"duration_days"`
        AmountStars     int64  `json:"amount_stars"`
        FiatCurrency    string `json:"fiat_currency"`
        FiatAmount      int64  `json:"fiat_amount"`
        StoreProduct    string `json:"store_product"`
        StoreQuantity   int    `json:"store_quantity"`
        Enabled         bool   `json:"enabled"`
        SortOrder       int    `json:"sort_order"`
        Label           string `json:"label"`
        ExpectedVersion int64  `json:"expected_version"`
}

type GrantStarsRequest struct {
        CommandMeta
        UserID int64 `json:"user_id"`
        Amount int64 `json:"amount"`
        // Раунд 54: расширенная выдача. Пустые значения сохраняют историческое
        // поведение (звёзды, reason=adjust, описание транзакции = Reason) —
        // старые клиенты панели не ломаются.
        // Currency — "stars"|"ton"; TransactionType — "fragment"|"google_play"|
        // "app_store"|"ads"|"telegram"; ChannelID — цель-канал/мегагруппа
        // (UserID при этом игнорируется); Comment — опциональный комментарий
        // транзакции (не копируется из аудита).
        Currency        string `json:"currency,omitempty"`
        TransactionType string `json:"transaction_type,omitempty"`
        ChannelID       int64  `json:"channel_id,omitempty"`
        Comment         string `json:"comment,omitempty"`
        // SenderUserID (раунд 55) — служебный аккаунт (флаг service_account), от
        // имени которого уходит сервисное сообщение и записывается транзакция типа
        // «telegram» («Неизвестный пользователь»). 0 = 777000.
        SenderUserID int64 `json:"sender_user_id,omitempty"`
}

type SetVerifiedRequest struct {
        CommandMeta
        UserID   int64 `json:"user_id"`
        Verified bool  `json:"verified"`
}

type SetChannelVerifiedRequest struct {
        CommandMeta
        ChannelID int64 `json:"channel_id"`
        Verified  bool  `json:"verified"`
}

type SetUserFlagsRequest struct {
        CommandMeta
        UserID int64 `json:"user_id"`
        Scam   bool  `json:"scam"`
        Fake   bool  `json:"fake"`
}

type SetChannelFlagsRequest struct {
        CommandMeta
        ChannelID int64 `json:"channel_id"`
        Scam      bool  `json:"scam"`
        Fake      bool  `json:"fake"`
}

type SetSupportRequest struct {
        CommandMeta
        UserID  int64 `json:"user_id"`
        Support bool  `json:"support"`
}

// SetServiceAccountRequest — раунд 45: выставить/снять флаг service_account
// (миграция 0200): служебные аккаунты и боты не получают подарки
// (USER_GIFT_UNAVAILABLE / PEER_ID_INVALID), но сами дарят свободно. Флаг не
// связан с support.
type SetServiceAccountRequest struct {
        CommandMeta
        UserID         int64 `json:"user_id"`
        ServiceAccount bool  `json:"service_account"`
}

// SetFactcheckerRequest — раунд 64: выставить/снять флаг factchecker
// (миграция 0214): право управления факт-чеками постов каналов. Ботам
// дополнительно требуется service_account (правило users.CanEditFactChecks).
type SetFactcheckerRequest struct {
        CommandMeta
        UserID      int64 `json:"user_id"`
        Factchecker bool  `json:"factchecker"`
}

type SetUsernameRequest struct {
        CommandMeta
        UserID   int64  `json:"user_id"`
        Username string `json:"username"`
}

type SetProfileRequest struct {
        CommandMeta
        UserID    int64  `json:"user_id"`
        FirstName string `json:"first_name"`
        LastName  string `json:"last_name"`
}

type SetPhoneRequest struct {
        CommandMeta
        UserID int64  `json:"user_id"`
        Phone  string `json:"phone"`
}

type SetLoginEmailRequest struct {
        CommandMeta
        UserID int64  `json:"user_id"`
        Email  string `json:"email"`
}

type SetAccountAvatarRequest struct {
        CommandMeta
        UserID        int64  `json:"user_id"`
        FileName      string `json:"file_name"`
        ContentSHA256 string `json:"content_sha256"`
        Data          []byte `json:"-"`
}

type SetChannelAvatarRequest struct {
        CommandMeta
        ChannelID     int64  `json:"channel_id"`
        FileName      string `json:"file_name"`
        ContentSHA256 string `json:"content_sha256"`
        Data          []byte `json:"-"`
}

type SetChannelUsernameRequest struct {
        CommandMeta
        ChannelID int64  `json:"channel_id"`
        Username  string `json:"username"`
}

type PeerColorInput struct {
        ForProfile        bool  `json:"for_profile"`
        HasColor          bool  `json:"has_color"`
        Color             int   `json:"color"`
        BackgroundEmojiID int64 `json:"background_emoji_id,string"`
}

type SetUserColorRequest struct {
        CommandMeta
        UserID int64 `json:"user_id"`
        PeerColorInput
}

type SetChannelColorRequest struct {
        CommandMeta
        ChannelID int64 `json:"channel_id"`
        PeerColorInput
}

type EmojiStatusInput struct {
        DocumentID int64 `json:"document_id,string"`
        Until      int   `json:"until"`
}

type SetUserEmojiStatusRequest struct {
        CommandMeta
        UserID int64 `json:"user_id"`
        EmojiStatusInput
}

type SetChannelEmojiStatusRequest struct {
        CommandMeta
        ChannelID int64 `json:"channel_id"`
        EmojiStatusInput
}

type SetChannelSettingsRequest struct {
        CommandMeta
        ChannelID          int64 `json:"channel_id"`
        Gigagroup          *bool `json:"gigagroup,omitempty"`
        AntiSpam           *bool `json:"antispam,omitempty"`
        ParticipantsHidden *bool `json:"participants_hidden,omitempty"`
        NoForwards         *bool `json:"noforwards,omitempty"`
        JoinToSend         *bool `json:"join_to_send,omitempty"`
        JoinRequest        *bool `json:"join_request,omitempty"`
        SlowmodeSeconds    *int  `json:"slowmode_seconds,omitempty"`
}

type CreateBotRequest struct {
        CommandMeta
        OwnerUserID int64  `json:"owner_user_id"`
        Name        string `json:"name"`
        Username    string `json:"username"`
}

type CreateBroadcastRequest struct {
        CommandMeta
        Message    string  `json:"message"`
        TargetMode string  `json:"target_mode"`
        UserIDs    []int64 `json:"user_ids,omitempty"`
}

type SetStickerSetArchivedRequest struct {
        CommandMeta
        SetID    int64 `json:"set_id,string"`
        Archived bool  `json:"archived"`
}

type SetStickerSetSortOrderRequest struct {
        CommandMeta
        SetID     int64 `json:"set_id,string"`
        SortOrder int   `json:"sort_order"`
}

type RenameStickerSetRequest struct {
        CommandMeta
        SetID int64  `json:"set_id,string"`
        Title string `json:"title"`
}

type DeleteStickerSetRequest struct {
        CommandMeta
        SetID int64 `json:"set_id,string"`
}

type CreateStickerSetRequest struct {
        CommandMeta
        Title         string `json:"title"`
        ShortName     string `json:"short_name"`
        Kind          string `json:"kind"`
        Emoji         string `json:"emoji"`
        Keywords      string `json:"keywords,omitempty"`
        FileName      string `json:"file_name"`
        ContentSHA256 string `json:"content_sha256,omitempty"`
        Data          []byte `json:"-"`
}

type AddStickerToSetRequest struct {
        CommandMeta
        SetID         int64  `json:"set_id,string"`
        Emoji         string `json:"emoji"`
        Keywords      string `json:"keywords,omitempty"`
        FileName      string `json:"file_name"`
        ContentSHA256 string `json:"content_sha256,omitempty"`
        Data          []byte `json:"-"`
}

type RemoveStickerFromSetRequest struct {
        CommandMeta
        SetID      int64 `json:"set_id,string"`
        DocumentID int64 `json:"document_id,string"`
}

type CreateGifCatalogEntryRequest struct {
        CommandMeta
        Title         string `json:"title"`
        FileName      string `json:"file_name"`
        Data          []byte `json:"-"`
        ContentSHA256 string `json:"content_sha256,omitempty"`
}

type SetGifCatalogEnabledRequest struct {
        CommandMeta
        ID      int64 `json:"id,string"`
        Enabled bool  `json:"enabled"`
}

type SetGifCatalogSortOrderRequest struct {
        CommandMeta
        ID        int64 `json:"id,string"`
        SortOrder int   `json:"sort_order"`
}

type DeleteGifCatalogEntryRequest struct {
        CommandMeta
        ID int64 `json:"id,string"`
}

// SetBotPopularityRequest (раунд 56) — настройка популярности бота:
// месячная аудитория (число пользователей бота в месяц) и флаг is_popular_bot,
// при активации которого бот отображается клиенту в списке популярных ботов
// (bots.getPopularAppBots).
type SetBotPopularityRequest struct {
        CommandMeta
        BotUserID    int64 `json:"bot_user_id"`
        MonthlyUsers int64 `json:"monthly_users"`
        Popular      bool  `json:"popular"`
}

type DeleteBotRequest struct {
        CommandMeta
        BotUserID int64 `json:"bot_user_id"`
}

type ExportBotTokenRequest struct {
        CommandMeta
        BotUserID int64 `json:"bot_user_id"`
}

// MintCollectibleUsernameRequest mints a collectible username asset. At most one
// of OwnerUserID / OwnerChannelID may be set: neither mints into the operator
// vault, one assigns the asset to that holder in the same command.
//
// Amount and CryptoAmount are minor units (nanotons for TON), so they cross the
// JSON boundary as decimal strings and stay exact. PurchaseDate is an optional
// Unix timestamp; zero is stamped with the command clock.
type MintCollectibleUsernameRequest struct {
        CommandMeta
        Username       string `json:"username"`
        OwnerUserID    int64  `json:"owner_user_id,string,omitempty"`
        OwnerChannelID int64  `json:"owner_channel_id,string,omitempty"`
        Currency       string `json:"currency"`
        Amount         int64  `json:"amount,string"`
        CryptoCurrency string `json:"crypto_currency,omitempty"`
        CryptoAmount   int64  `json:"crypto_amount,string,omitempty"`
        URL            string `json:"url,omitempty"`
        PurchaseDate   int64  `json:"purchase_date,omitempty"`
}

// TransferCollectibleUsernameRequest moves an asset out of the vault or between
// holders. Exactly one of ToUserID / ToChannelID identifies the new holder.
type TransferCollectibleUsernameRequest struct {
        CommandMeta
        Username    string `json:"username"`
        ToUserID    int64  `json:"to_user_id,string,omitempty"`
        ToChannelID int64  `json:"to_channel_id,string,omitempty"`
}

// RevokeCollectibleUsernameRequest returns an asset to the vault, or retires it
// permanently when Burn is set.
type RevokeCollectibleUsernameRequest struct {
        CommandMeta
        Username string `json:"username"`
        Burn     bool   `json:"burn"`
}

// DeleteCollectibleUsernameRequest erases a collectible asset entirely. Unlike a
// burn, which retires the asset and keeps its provenance, this drops the record
// and frees the name for a fresh issue -- the escape hatch for a mistaken mint.
type DeleteCollectibleUsernameRequest struct {
        CommandMeta
        Username string `json:"username"`
}

type MintCollectiblePhoneRequest struct {
        CommandMeta
        Phone          string                      `json:"phone"`
        Tier           domain.CollectiblePhoneTier `json:"tier"`
        OwnerUserID    int64                       `json:"owner_user_id,string,omitempty"`
        Currency       string                      `json:"currency"`
        Amount         int64                       `json:"amount,string"`
        CryptoCurrency string                      `json:"crypto_currency,omitempty"`
        CryptoAmount   int64                       `json:"crypto_amount,string,omitempty"`
        URL            string                      `json:"url,omitempty"`
        PurchaseDate   int64                       `json:"purchase_date,omitempty"`
}

type UpdateCollectiblePhonePriceRequest struct {
        CommandMeta
        Phone          string `json:"phone"`
        Currency       string `json:"currency"`
        Amount         int64  `json:"amount,string"`
        CryptoCurrency string `json:"crypto_currency"`
        CryptoAmount   int64  `json:"crypto_amount,string"`
}

type TransferCollectiblePhoneRequest struct {
        CommandMeta
        Phone    string `json:"phone"`
        ToUserID int64  `json:"to_user_id,string"`
}
type RevokeCollectiblePhoneRequest struct {
        CommandMeta
        Phone string `json:"phone"`
        Burn  bool   `json:"burn"`
}
type DeleteCollectiblePhoneRequest struct {
        CommandMeta
        Phone string `json:"phone"`
}

// RecomputeAccountRatingRequest forces one user's composite rating to be
// recomputed from the current contribution signals.
type RecomputeAccountRatingRequest struct {
        CommandMeta
        UserID int64 `json:"user_id,string"`
}

// AdjustAccountRatingRequest moves one user's manual rating component by a
// signed delta. The delta survives recomputes, so it is the operator's durable
// override rather than a one-off nudge.
type AdjustAccountRatingRequest struct {
        CommandMeta
        UserID int64 `json:"user_id,string"`
        Amount int64 `json:"amount,string"`
}

type RevokeSessionsRequest struct {
        CommandMeta
        UserID    int64 `json:"user_id"`
        Hash      int64 `json:"hash,omitempty"`
        KeepHash  int64 `json:"keep_hash,omitempty"`
        RevokeAll bool  `json:"revoke_all,omitempty"`
}

type DeletePrivateMessagesRequest struct {
        CommandMeta
        OwnerUserID int64       `json:"owner_user_id"`
        Peer        domain.Peer `json:"peer"`
        IDs         []int       `json:"ids"`
        Revoke      bool        `json:"revoke"`
}

type DeletePrivateHistoryRequest struct {
        CommandMeta
        OwnerUserID int64       `json:"owner_user_id"`
        Peer        domain.Peer `json:"peer"`
        MaxID       int         `json:"max_id,omitempty"`
        MinDate     int         `json:"min_date,omitempty"`
        MaxDate     int         `json:"max_date,omitempty"`
        JustClear   bool        `json:"just_clear,omitempty"`
        Revoke      bool        `json:"revoke"`
        MaxBatches  int         `json:"max_batches,omitempty"`
}

// AccountFreeze returns the durable account-level freeze state. A missing row
// is the only non-frozen default; invalid active rows are rejected by the
// store/schema instead of normalized on read.
func (s *Service) AccountFreeze(ctx context.Context, userID int64) (domain.AccountFreeze, bool, error) {
        if s == nil || s.restrictions == nil || userID == 0 {
                return domain.AccountFreeze{}, false, nil
        }
        freeze, found, err := s.restrictions.GetAccountFreeze(ctx, userID)
        if err != nil || !found {
                return freeze, found, err
        }
        if err := validateAccountFreeze(freeze); err != nil {
                return domain.AccountFreeze{}, false, fmt.Errorf("invalid durable account freeze for user %d: %w", userID, err)
        }
        return freeze, true, nil
}

// AccountFreezes is the bounded-query projection API used by user hydration.
// Production stores use array batches; lightweight test stores keep the exact
// same semantics through the single-row fallback.
func (s *Service) AccountFreezes(ctx context.Context, userIDs []int64) (map[int64]domain.AccountFreeze, error) {
        out := make(map[int64]domain.AccountFreeze)
        if s == nil || s.restrictions == nil || len(userIDs) == 0 {
                return out, nil
        }
        ids := uniqueFreezeUserIDs(userIDs)
        if batch, ok := s.restrictions.(accountFreezeBatchStore); ok {
                const batchSize = 1000
                for start := 0; start < len(ids); start += batchSize {
                        end := min(start+batchSize, len(ids))
                        items, err := batch.GetAccountFreezes(ctx, ids[start:end])
                        if err != nil {
                                return nil, err
                        }
                        for id, freeze := range items {
                                if err := validateAccountFreeze(freeze); err != nil {
                                        return nil, fmt.Errorf("invalid durable account freeze for user %d: %w", id, err)
                                }
                                if freeze.Frozen {
                                        out[id] = freeze
                                }
                        }
                }
                return out, nil
        }
        for _, id := range ids {
                freeze, found, err := s.AccountFreeze(ctx, id)
                if err != nil {
                        return nil, err
                }
                if found && freeze.Frozen {
                        out[id] = freeze
                }
        }
        return out, nil
}

func uniqueFreezeUserIDs(userIDs []int64) []int64 {
        out := make([]int64, 0, len(userIDs))
        seen := make(map[int64]struct{}, len(userIDs))
        for _, id := range userIDs {
                if id == 0 {
                        continue
                }
                if _, ok := seen[id]; ok {
                        continue
                }
                seen[id] = struct{}{}
                out = append(out, id)
        }
        return out
}

func (s *Service) ClaimAccountFreezeNotifications(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]domain.AccountFreezeNotification, error) {
        store, ok := s.restrictions.(accountFreezeNotificationStore)
        if !ok {
                return nil, nil
        }
        return store.ClaimAccountFreezeNotifications(ctx, now, limit, lease)
}

func (s *Service) CompleteAccountFreezeNotification(ctx context.Context, id, version int64, now time.Time) error {
        store, ok := s.restrictions.(accountFreezeNotificationStore)
        if !ok {
                return nil
        }
        return store.CompleteAccountFreezeNotification(ctx, id, version, now)
}

func validateAccountFreeze(freeze domain.AccountFreeze) error {
        if !freeze.Frozen {
                if !freeze.Since.IsZero() || !freeze.Until.IsZero() || freeze.AppealURL != "" {
                        return fmt.Errorf("inactive freeze retains client-visible state")
                }
                return nil
        }
        if freeze.Since.IsZero() || freeze.Until.IsZero() || !freeze.Until.After(freeze.Since) ||
                freeze.Since.Unix() <= 0 || freeze.Until.Unix() > math.MaxInt32 {
                return fmt.Errorf("active freeze has invalid since/until")
        }
        if len(freeze.AppealURL) > maxFreezeAppealURLLength {
                return fmt.Errorf("active freeze appeal URL is too long")
        }
        parsed, err := url.ParseRequestURI(freeze.AppealURL)
        if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
                return fmt.Errorf("active freeze has invalid appeal URL")
        }
        return nil
}

func (s *Service) CanSendMessages(ctx context.Context, userID int64) error {
        freeze, found, err := s.AccountFreeze(ctx, userID)
        if err != nil {
                return err
        }
        if found && freeze.Frozen {
                return domain.ErrUserFrozen
        }
        return nil
}

func (s *Service) SetAccountFrozen(ctx context.Context, req SetAccountFrozenRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.restrictions == nil {
                return CommandResult{}, fmt.Errorf("admin restriction store is not configured")
        }
        now := s.now().UTC()
        appealURL := strings.TrimSpace(req.AppealURL)
        if req.Frozen {
                if req.Until.IsZero() || req.Until.Unix() > math.MaxInt32 {
                        return CommandResult{}, fmt.Errorf("freeze_until must be a non-zero int32 Unix timestamp")
                }
                if len(appealURL) > maxFreezeAppealURLLength {
                        return CommandResult{}, fmt.Errorf("freeze_appeal_url must be <= %d bytes", maxFreezeAppealURLLength)
                }
                parsed, err := url.ParseRequestURI(appealURL)
                if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
                        return CommandResult{}, fmt.Errorf("freeze_appeal_url must be an absolute HTTP(S) URL")
                }
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetAccountFrozen, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                // Keep this time-relative check inside runCommand: a completed command ID
                // must remain replayable after its deadline, while a new stale request is
                // recorded as failed and cannot mutate the restriction row.
                if req.Frozen && !req.Until.After(now) {
                        return CommandResult{}, fmt.Errorf("freeze_until must be in the future")
                }
                prev, found, err := s.restrictions.GetAccountFreeze(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                next := domain.AccountFreeze{
                        UserID:    req.UserID,
                        Frozen:    req.Frozen,
                        Reason:    req.Reason,
                        Actor:     req.Actor,
                        CommandID: req.CommandID,
                }
                if req.Frozen {
                        next.Since = now
                        if found && prev.Frozen {
                                next.Since = prev.Since
                        }
                        next.Until = req.Until.UTC()
                        next.AppealURL = appealURL
                        if !next.Until.After(next.Since) {
                                return CommandResult{}, fmt.Errorf("freeze_until must be after freeze_since")
                        }
                }
                wouldChange := !found || prev.Frozen != next.Frozen ||
                        !prev.Since.Equal(next.Since) || !prev.Until.Equal(next.Until) ||
                        prev.AppealURL != next.AppealURL
                details := map[string]any{
                        "previous_frozen": found && prev.Frozen,
                        "new_frozen":      req.Frozen,
                        "would_change":    wouldChange,
                }
                if req.Frozen {
                        details["freeze_since"] = next.Since.Format(time.RFC3339)
                        details["freeze_until"] = next.Until.Format(time.RFC3339)
                        details["freeze_appeal_url"] = next.AppealURL
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.restrictions.SetAccountFreeze(ctx, next)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_at"] = updated.UpdatedAt.UTC().Format(time.RFC3339)
                details["version"] = updated.Version
                if err := s.notifyAccountFreezeChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "account freeze updated", Details: details}, nil
        })
}

func (s *Service) GrantPremium(ctx context.Context, req GrantPremiumRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if req.Months < 0 || req.Months > maxPremiumMonths {
                return CommandResult{}, fmt.Errorf("months must be between 0 and %d", maxPremiumMonths)
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionGrantPremium, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                if u.Bot {
                        return CommandResult{}, domain.ErrPremiumBotUnsupported
                }
                details := premiumCommandDetails(u, req.Months, s.now())
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                // Раунд 62: настраиваемая выдача — отправитель/получатель сервисных
                // сообщений и режим гифткода/приза. Получатель по умолчанию — сам
                // целевой аккаунт; отправитель по умолчанию — 777000. Выдача
                // (прямая или через активацию гифткода) прибавляет срок к
                // действующей подписке получателя.
                recipientID := req.UserID
                // Раунд 64: типы пиров строк «от» и «для» (user/channel).
                recipientPeerType := adminGiftPeerType(req.RecipientPeer)
                senderPeerType := adminGiftPeerType(req.SenderPeer)
                // Раунд 64: канал-получатель — в поле получателя пишется id канала;
                // пользовательский поиск в этом случае не выполняется.
                codeToID := req.UserID
                if req.RecipientUserID > 0 && req.RecipientUserID != req.UserID {
                        codeToID = req.RecipientUserID
                }
                if recipientPeerType == domain.PremiumPeerChannel {
                        if _, cerr := s.adminChannelExists(ctx, codeToID); cerr != nil {
                                return CommandResult{}, cerr
                        }
                        details["recipient_peer_type"] = "channel"
                        details["recipient_peer_id"] = codeToID
                        recipientID = codeToID
                } else {
                        recipientID = codeToID
                        if codeToID != req.UserID {
                                recipient, rfound, rerr := s.users.AdminUser(ctx, codeToID)
                                if rerr != nil {
                                        return CommandResult{}, rerr
                                }
                                if !rfound {
                                        return CommandResult{}, domain.ErrUserNotFound
                                }
                                if recipient.Bot {
                                        return CommandResult{}, domain.ErrPremiumBotUnsupported
                                }
                                details["recipient_user_id"] = recipientID
                        }
                }
                senderID := domain.OfficialSystemUserID
                codeFromID := int64(0)
                if req.SenderUserID > 0 && req.SenderUserID != domain.OfficialSystemUserID {
                        if senderPeerType == domain.PremiumPeerChannel {
                                // Раунд 64: канал в поле «от» — пира уходит в данные
                                // гифткода (checkedGiftCode.from_id, «От»); приватное
                                // сервисное сообщение всё равно уходит от 777000.
                                if _, serr := s.adminChannelExists(ctx, req.SenderUserID); serr != nil {
                                        return CommandResult{}, serr
                                }
                                details["sender_peer_type"] = "channel"
                                codeFromID = req.SenderUserID
                        } else {
                                sender, sfound, serr := s.users.AdminUser(ctx, req.SenderUserID)
                                if serr != nil {
                                        return CommandResult{}, serr
                                }
                                if !sfound {
                                        return CommandResult{}, domain.ErrUserNotFound
                                }
                                if sender.Bot {
                                        return CommandResult{}, fmt.Errorf("sender_user_id must be a user account")
                                }
                                senderID = req.SenderUserID
                                codeFromID = req.SenderUserID
                        }
                        details["sender_user_id"] = req.SenderUserID
                } else if senderPeerType == domain.PremiumPeerChannel {
                        return CommandResult{}, fmt.Errorf("sender_peer_type=channel requires sender_user_id")
                }
                var updated domain.User
                durationDays := req.Months * 30
                priceStars := int64(premiumPlanFallbackStarsPerMonth) * int64(req.Months)
                giftSlug := ""
                if s.premium != nil {
                        actorID := premiumAdminActorID(req.Actor)
                        if req.Months == 0 {
                                updated, err = s.premium.Revoke(ctx, domain.PremiumAdminRevokeRequest{
                                        UserID: req.UserID, ActorUserID: actorID, Date: int(s.now().Unix()),
                                        Reason: req.Reason, CommandKey: strings.TrimSpace(req.CommandID),
                                })
                        } else {
                                if plan, planErr := s.premium.Plan(ctx, req.Months); planErr == nil {
                                        if plan.DurationDays > 0 {
                                                durationDays = plan.DurationDays
                                        }
                                        if plan.AmountStars > 0 {
                                                priceStars = plan.AmountStars
                                        }
                                } else if !errors.Is(planErr, domain.ErrPremiumPlanUnavailable) {
                                        return CommandResult{}, planErr
                                }
                                if req.AsGiftcode || req.AsPrize {
                                        // Раунд 62: гифткод вместо прямой выдачи; as_prize
                                        // добавляет полную цену приза в messageActionGiftCode.
                                        // Раунд 64: пиры «от»/«для» (user/channel) уходят в
                                        // данные гифткода (checkedGiftCode from_id/to_id).
                                        codeFromType := domain.PremiumPeerUser
                                        if senderPeerType == domain.PremiumPeerChannel && codeFromID > 0 {
                                                codeFromType = domain.PremiumPeerChannel
                                        }
                                        codeToType := domain.PremiumPeerUser
                                        if recipientPeerType == domain.PremiumPeerChannel && codeToID > 0 {
                                                codeToType = domain.PremiumPeerChannel
                                        }
                                        code, cerr := s.premium.CreateGiftCode(ctx, domain.PremiumGiftCodeCreateRequest{
                                                Months: req.Months, DurationDays: durationDays, CreatedBy: actorID,
                                                ActorUserID: actorID, Date: int(s.now().Unix()),
                                                CommandKey: strings.TrimSpace(req.CommandID),
                                                Reason: req.Reason,
                                                FromPeerType: codeFromType, FromPeerID: codeFromID,
                                                ToPeerType: codeToType, ToPeerID: codeToID,
                                                AsPrize: req.AsPrize,
                                        })
                                        if cerr != nil {
                                                return CommandResult{}, cerr
                                        }
                                        giftSlug = code.Slug
                                        details["gift_code_slug"] = code.Slug
                                        updated = u
                                } else {
                                        _, updated, err = s.premium.Grant(ctx, domain.PremiumAdminGrantRequest{
                                                UserID: req.UserID, ActorUserID: actorID, Months: req.Months,
                                                DurationDays: durationDays, Date: int(s.now().Unix()),
                                                Reason: req.Reason, CommandKey: strings.TrimSpace(req.CommandID),
                                                // fixes 22 #3: строка отправителя и режим гифткода наследуются из
                                                // админки — раньше поля терялись и сообщения уходили от 0 без цены.
                                                AsGiftcode:   req.AsGiftcode,
                                                SenderUserID: req.SenderUserID,
                                                })
                                }
                        }
                } else {
                        if req.AsGiftcode || req.AsPrize {
                                return CommandResult{}, fmt.Errorf("premium dependency is not configured")
                        }
                        updated, err = s.users.GrantPremium(ctx, req.UserID, req.Months)
                }
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_premium_until"] = updated.PremiumUntil
                details["updated_premium_active"] = updated.PremiumActiveAt(s.now().Unix())
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                // Раунд 56: сервисное сообщение «[пользователь] отправил подарок
                // стоимостью n TON (~ n $)» с блоком премиум-подарка
                // (messageActionGiftPremium с crypto-парой) от имени выбранного
                // отправителя. Раунд 62: as_giftcode/as_prize уходят
                // messageActionGiftCode с гифткодом; только при выдаче (months>0).
                if req.Months > 0 && s.giftMessages != nil {
                        nanoton := domain.PremiumGiftTonNanoton(priceStars)
                        var gerr error
                        if req.AsGiftcode || req.AsPrize {
                                action := domain.MessageGiftCodeAction{
                                        // Раунд 64: дни точные (months*30 или дни плана) —
                                        // клиент рисует текст («7 месяцев») и вариант подарка
                                        // (1-5 зелёный «2», 6-11 синий «3», 12+ красный «4»).
                                        Days: durationDays,
                                        Slug: giftSlug,
                                }
                                if req.AsPrize {
                                        // Раунд 62/64: призовое сообщение — полная цена
                                        // (currency/amount/crypto-пара) и via_giveaway:
                                        // клиент рисует «Подарочную ссылку» и в сообщении,
                                        // и при открытии ссылки.
                                        action.Currency = "USD"
                                        action.Amount = domain.GiftTonUsdCents(nanoton)
                                        action.CryptoCurrency = "TON"
                                        action.CryptoAmount = nanoton
                                        action.ViaGiveaway = true
                                        if senderPeerType == domain.PremiumPeerChannel && req.SenderUserID > 0 {
                                                action.BoostPeer = domain.Peer{Type: domain.PeerTypeChannel, ID: req.SenderUserID}
                                        }
                                }
                                gerr = s.giftMessages.SendSystemGiftCodeServiceMessage(ctx, senderID, recipientID,
                                        strings.TrimSpace(req.CommandID), action, int(s.now().Unix()))
                        } else {
                                gerr = s.giftMessages.SendSystemGiftPremiumServiceMessage(ctx, senderID, recipientID,
                                        strings.TrimSpace(req.CommandID), domain.MessageGiftPremiumAction{
                                                Currency: "USD", Amount: domain.GiftTonUsdCents(nanoton),
                                                Days:           durationDays,
                                                CryptoCurrency: "TON", CryptoAmount: nanoton,
                                        }, int(s.now().Unix()))
                        }
                        if gerr != nil {
                                details["gift_message_error"] = gerr.Error()
                        }
                }
                msg := "premium updated"
                if req.Months == 0 {
                        msg = "premium cleared"
                }
                return CommandResult{Message: msg, Details: details}, nil
        })
}

// adminGiftPeerType нормализует строковый тип пира «от»/«для» из админ-API:
// "channel" → канал, любое другое значение (включая пустое) → пользователь.
func adminGiftPeerType(raw string) domain.PremiumGiftPeerType {
        if strings.EqualFold(strings.TrimSpace(raw), string(domain.PremiumPeerChannel)) {
                return domain.PremiumPeerChannel
        }
        return domain.PremiumPeerUser
}

// giftPeerID — id пира гифткода (пользователь или канал).
func giftPeerID(peerType domain.PremiumGiftPeerType, id int64) int64 {
        if peerType == domain.PremiumPeerChannel {
                return id
        }
        return id
}

// adminChannelExists проверяет существование канала для типов пиров гифткода.
func (s *Service) adminChannelExists(ctx context.Context, channelID int64) (domain.Channel, error) {
        if s == nil || s.channels == nil {
                return domain.Channel{}, fmt.Errorf("admin channels dependency is not configured")
        }
        if channelID <= 0 {
                return domain.Channel{}, fmt.Errorf("channel id is required for channel peers")
        }
        ch, err := s.channels.GetChannelByID(ctx, channelID)
        if err != nil {
                return domain.Channel{}, err
        }
        return ch, nil
}

func (s *Service) RefundPremium(ctx context.Context, req RefundPremiumRequest) (CommandResult, error) {
        if req.PaymentIntentID <= 0 {
                return CommandResult{}, fmt.Errorf("payment_intent_id is required")
        }
        if s == nil || s.premium == nil {
                return CommandResult{}, fmt.Errorf("admin premium dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRefundPremium, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"payment_intent_id": req.PaymentIntentID}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                result, err := s.premium.Refund(ctx, domain.PremiumRefundRequest{
                        PaymentIntentID: req.PaymentIntentID,
                        ActorUserID:     premiumAdminActorID(req.Actor),
                        Date:            int(s.now().Unix()),
                        Reason:          req.Reason,
                        CommandKey:      strings.TrimSpace(req.CommandID),
                })
                if err != nil {
                        return CommandResult{}, err
                }
                details["buyer_user_id"] = result.Form.BuyerUserID
                details["recipient_user_id"] = result.Form.RecipientUserID
                details["amount_stars"] = result.Form.AmountStars
                details["months"] = result.Form.Months
                details["updated_premium_until"] = result.User.PremiumUntil
                details["updated_stars_balance"] = result.Balance.Balance
                if err := s.notifyUserChanged(ctx, result.User); err != nil {
                        details["user_notify_error"] = err.Error()
                }
                if err := s.notifyStarsBalanceChanged(ctx, result.Balance); err != nil {
                        details["stars_notify_error"] = err.Error()
                }
                return CommandResult{Message: "premium payment refunded", Details: details}, nil
        })
}

func (s *Service) PremiumEntitlements(
        ctx context.Context,
        userID int64,
        limit int,
) ([]domain.PremiumEntitlement, error) {
        if userID <= 0 {
                return nil, fmt.Errorf("user_id is required")
        }
        if s == nil || s.premium == nil {
                return nil, fmt.Errorf("admin premium dependency is not configured")
        }
        return s.premium.Entitlements(ctx, userID, limit)
}

func (s *Service) PremiumPayment(
        ctx context.Context,
        paymentIntentID int64,
) (domain.PremiumPaymentDetails, bool, error) {
        if paymentIntentID <= 0 {
                return domain.PremiumPaymentDetails{}, false, fmt.Errorf("payment_intent_id is required")
        }
        if s == nil || s.premium == nil {
                return domain.PremiumPaymentDetails{}, false, fmt.Errorf("admin premium dependency is not configured")
        }
        return s.premium.Payment(ctx, paymentIntentID)
}

func (s *Service) PremiumPlans(ctx context.Context) ([]domain.PremiumPlan, error) {
        if s == nil || s.premium == nil {
                return nil, fmt.Errorf("admin premium dependency is not configured")
        }
        return s.premium.Catalog(ctx)
}

func (s *Service) UpsertPremiumPlan(
        ctx context.Context,
        req UpsertPremiumPlanRequest,
) (CommandResult, error) {
        req.Label = strings.TrimSpace(req.Label)
        if s == nil || s.premium == nil {
                return CommandResult{}, fmt.Errorf("admin premium dependency is not configured")
        }
        validation := domain.PremiumPlanUpsertRequest{
                Months: req.Months, DurationDays: req.DurationDays, AmountStars: req.AmountStars,
                FiatCurrency: req.FiatCurrency, FiatAmount: req.FiatAmount,
                StoreProduct: req.StoreProduct, StoreQuantity: req.StoreQuantity,
                Enabled: req.Enabled, SortOrder: req.SortOrder, Label: req.Label,
                ExpectedVersion: req.ExpectedVersion, ActorUserID: 1, Date: 1,
                Reason: strings.TrimSpace(req.Reason), CommandKey: strings.TrimSpace(req.CommandID),
        }
        if !validation.Valid() {
                return CommandResult{}, domain.ErrPremiumPlanInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionUpsertPremiumPlan, 0, domain.Peer{}, req,
                func() (CommandResult, error) {
                        details := map[string]any{
                                "months": req.Months, "duration_days": req.DurationDays,
                                "amount_stars": req.AmountStars, "enabled": req.Enabled,
                                "fiat_currency": req.FiatCurrency, "fiat_amount": req.FiatAmount,
                                "store_product": req.StoreProduct, "store_quantity": req.StoreQuantity,
                                "sort_order": req.SortOrder, "label": req.Label,
                                "expected_version": req.ExpectedVersion,
                        }
                        if req.DryRun {
                                return CommandResult{Message: "premium plan validated", Details: details}, nil
                        }
                        updated, err := s.premium.UpsertPlan(ctx, domain.PremiumPlanUpsertRequest{
                                Months: req.Months, DurationDays: req.DurationDays, AmountStars: req.AmountStars,
                                FiatCurrency: req.FiatCurrency, FiatAmount: req.FiatAmount,
                                StoreProduct: req.StoreProduct, StoreQuantity: req.StoreQuantity,
                                Enabled: req.Enabled, SortOrder: req.SortOrder, Label: req.Label,
                                ExpectedVersion: req.ExpectedVersion,
                                ActorUserID:     premiumAdminActorID(req.Actor), Date: int(s.now().Unix()),
                                Reason: req.Reason, CommandKey: req.CommandID,
                        })
                        if err != nil {
                                return CommandResult{Details: details}, err
                        }
                        details["plan"] = updated
                        return CommandResult{Message: "premium plan saved", Details: details}, nil
                })
}

func (s *Service) GrantStars(ctx context.Context, req GrantStarsRequest) (CommandResult, error) {
        // Раунд 54: расширенная форма (валюта/тип транзакции/цель-канал/комментарий)
        // обрабатывается grantBalance; полностью пустые новые поля сохраняют
        // историческое поведение (звёзды, reason=adjust, описание=Reason) — старые
        // вызовы панели и скриптов не ломаются.
        if strings.TrimSpace(req.Currency) != "" || strings.TrimSpace(req.TransactionType) != "" ||
                req.ChannelID != 0 || strings.TrimSpace(req.Comment) != "" {
                return s.grantBalance(ctx, req)
        }
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if req.Amount <= 0 || req.Amount > maxStarsGrant {
                return CommandResult{}, fmt.Errorf("amount must be between 1 and %d", maxStarsGrant)
        }
        if s == nil || s.users == nil || s.stars == nil {
                return CommandResult{}, fmt.Errorf("admin stars dependencies are not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionGrantStars, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "amount":       req.Amount,
                        "username":     u.Username,
                        "phone":        u.Phone,
                        "would_credit": true,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                balance, err := s.stars.Credit(ctx, req.UserID, req.Amount, domain.StarsReasonAdjust, domain.Peer{}, "Admin Stars grant", req.Reason)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_balance"] = balance.Balance
                details["starting_grant_applied"] = balance.Granted
                if err := s.notifyStarsBalanceChanged(ctx, balance); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "stars granted", Details: details}, nil
        })
}

// grantBalance (раунды 54–55) — расширенная административная выдача:
// звёзды/TON пользователю, боту (обе — пользовательский леджер) или
// каналу/мегагруппе (канальные леджеры). Тип транзакции задаёт reason/peer
// леджерной строки (Fragment / Google Play / App Store / Реклама / «Бот для
// покупки звёзд» / «Unknown User»), Comment — опциональное описание
// транзакции, независимое от причины аудита. Выдача сопровождается
// сервисным сообщением (messageActionGiftStars / messageActionGiftTon) от
// выбранного служебного аккаунта (по умолчанию 777000): приватным для
// пользователя/бота, in-chat для канала/мегагруппы. Сообщение несёт цены
// продуктивного сервера (USD в центах + TON в нанотонах + stars) и публичный
// transaction_id записанной строки леджера.
func (s *Service) grantBalance(ctx context.Context, req GrantStarsRequest) (CommandResult, error) {
        currency := domain.AdminGrantCurrency(strings.ToLower(strings.TrimSpace(req.Currency)))
        if currency == "" {
                currency = domain.AdminGrantCurrencyStars
        }
        if !currency.Valid() {
                return CommandResult{}, fmt.Errorf("currency must be stars or ton")
        }
        txType := domain.AdminGrantTransactionType(strings.ToLower(strings.TrimSpace(req.TransactionType)))
        if txType == "" {
                txType = domain.AdminGrantTxTelegram
        }
        if !txType.Valid() {
                return CommandResult{}, fmt.Errorf("transaction_type must be fragment, google_play, app_store, ads, bot or telegram")
        }
        comment := strings.TrimSpace(req.Comment)
        if len(comment) > maxGrantCommentLength {
                return CommandResult{}, fmt.Errorf("comment must be <= %d bytes", maxGrantCommentLength)
        }
        senderID := req.SenderUserID
        if senderID == 0 {
                senderID = domain.OfficialSystemUserID
        }
        if err := s.validateGrantSender(ctx, txType, senderID); err != nil {
                return CommandResult{}, err
        }
        maxAmount := int64(maxStarsGrant)
        if currency == domain.AdminGrantCurrencyTon {
                maxAmount = maxTonGrant
        }
        if req.Amount <= 0 || req.Amount > maxAmount {
                return CommandResult{}, fmt.Errorf("amount must be between 1 and %d", maxAmount)
        }
        now := int(s.now().Unix())
        if req.ChannelID != 0 {
                if s.channels == nil {
                        return CommandResult{}, fmt.Errorf("admin channels dependency is not configured")
                }
                if s.balanceGrants == nil {
                        return CommandResult{}, fmt.Errorf("admin balance grants dependency is not configured")
                }
                target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
                return s.runCommand(ctx, req.CommandMeta, ActionGrantStars, req.UserID, target, req, func() (CommandResult, error) {
                        ch, err := s.channels.GetChannelByID(ctx, req.ChannelID)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        if ch.Deleted {
                                return CommandResult{}, domain.ErrChannelInvalid
                        }
                        details := map[string]any{
                                "currency": string(currency), "transaction_type": string(txType),
                                "amount": req.Amount, "channel_id": req.ChannelID, "channel_title": ch.Title,
                                "comment": comment, "would_credit": true, "sender_user_id": senderID,
                        }
                        if req.DryRun {
                                return CommandResult{Message: "dry-run completed", Details: details}, nil
                        }
                        var balance int64
                        var transactionID string
                        if currency == domain.AdminGrantCurrencyTon {
                                balance, transactionID, err = s.balanceGrants.AdminCreditChannelTon(ctx, req.ChannelID, req.Amount, txType.Reason(), txType.Peer(senderID), now, "", comment)
                        } else {
                                balance, transactionID, err = s.balanceGrants.AdminCreditChannelStars(ctx, req.ChannelID, req.Amount, txType.Reason(), txType.Peer(senderID), now, "", comment)
                        }
                        if err != nil {
                                return CommandResult{}, err
                        }
                        details["updated_balance"] = balance
                        details["transaction_id"] = transactionID
                        if s.channelGifts != nil {
                                if _, gerr := s.channelGifts.AppendGiftServiceMessage(ctx, req.ChannelID, domain.OfficialSystemUserID, now, channelGrantAction(currency, req.Amount, transactionID)); gerr != nil {
                                        details["gift_message_error"] = gerr.Error()
                                }
                        }
                        return CommandResult{Message: "balance granted", Details: details}, nil
                })
        }
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionGrantStars, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "currency": string(currency), "transaction_type": string(txType),
                        "amount": req.Amount, "username": u.Username, "phone": u.Phone,
                        "comment": comment, "would_credit": true, "sender_user_id": senderID,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                if currency == domain.AdminGrantCurrencyTon {
                        if s.balanceGrants == nil {
                                return CommandResult{}, fmt.Errorf("admin balance grants dependency is not configured")
                        }
                        balance, transactionID, err := s.balanceGrants.AdminCreditTon(ctx, req.UserID, req.Amount, txType.Reason(), txType.Peer(senderID), now, "", comment)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        details["updated_balance"] = balance
                        details["transaction_id"] = transactionID
                        if s.giftMessages != nil {
                                // Раунд 58: формат продуктивного сервера (скриншот с прода кода
                                // Дурова): messageActionGiftTon с USD-эквивалентом в центах
                                // (вычисляется из нанотонов) и crypto-парой TON в нанотонах.
                                // Раунд 59: transaction_id восстановлен — эталон показывает поле
                                // «Транзакция» в сообщении получателя (flags.0 проектируется только
                                // во вью получателя, !msg.Out). BalanceAfter привязывает к сообщению
                                // non-PTS updateStarsBalance в нанотонах.
                                gerr := s.giftMessages.SendSystemGiftTonServiceMessage(ctx, senderID, req.UserID, req.CommandID,
                                        domain.MessageGiftTonAction{
                                                Currency: "USD", Amount: domain.GiftTonUsdCents(req.Amount),
                                                CryptoCurrency: "TON", CryptoAmount: req.Amount,
                                                TransactionID: transactionID,
                                                BalanceAfter: balance,
                                        }, now)
                                if gerr != nil {
                                        details["gift_message_error"] = gerr.Error()
                                }
                        }
                        return CommandResult{Message: "ton granted", Details: details}, nil
                }
                if s.stars == nil {
                        return CommandResult{}, fmt.Errorf("admin stars dependencies are not configured")
                }
                transactionID := domain.NewStarsTransactionID(false)
                balance, err := s.stars.CreditWithTransactionID(ctx, req.UserID, req.Amount, txType.Reason(), txType.Peer(senderID), "", comment, transactionID)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_balance"] = balance.Balance
                details["starting_grant_applied"] = balance.Granted
                details["transaction_id"] = transactionID
                if err := s.notifyStarsBalanceChanged(ctx, balance); err != nil {
                        details["notify_error"] = err.Error()
                }
                if s.giftMessages != nil {
                        // Раунд 55: формат продуктивного сервера. Валюта XTR в подарочных
                        // сообщениях не используется (тот же дамп: currency=USD, amount —
                        // центы, crypto_currency=TON — цена в нанотонах, stars — количество).
                        crypto := domain.GiftStarsCryptoAmount(req.Amount)
                        gerr := s.giftMessages.SendSystemGiftStarsServiceMessage(ctx, senderID, req.UserID, req.CommandID,
                                domain.MessageGiftStarsAction{
                                        Currency: "USD", Amount: domain.GiftTonUsdCents(crypto),
                                        Stars: req.Amount, CryptoCurrency: "TON", CryptoAmount: crypto,
                                        TransactionID: transactionID, BalanceAfter: balance.Balance,
                                }, now)
                        if gerr != nil {
                                details["gift_message_error"] = gerr.Error()
                        }
                }
                return CommandResult{Message: "stars granted", Details: details}, nil
        })
}

// channelGrantAction — payload сервисного сообщения канала о зачислении
// (раунды 54–58). Цены продуктивного сервера: USD в центах + TON в нанотонах,
// звёзды — в поле stars.
// Раунд 58: TON-зачисление снова messageActionGiftTon — единый формат
// продуктивного сервера с личными выдачами; transaction_id не кодируется
// на проводе (в in-chat сообщении нет кнопки «Просмотр»).
func channelGrantAction(currency domain.AdminGrantCurrency, amount int64, transactionID string) domain.ChannelMessageAction {
        if currency == domain.AdminGrantCurrencyTon {
                return domain.ChannelMessageAction{Type: domain.ChannelActionGiftTon, GiftTon: &domain.MessageGiftTonAction{
                        Currency: "USD", Amount: domain.GiftTonUsdCents(amount),
                        CryptoCurrency: "TON", CryptoAmount: amount}}
        }
        crypto := domain.GiftStarsCryptoAmount(amount)
        return domain.ChannelMessageAction{Type: domain.ChannelActionGiftStars, GiftStars: &domain.MessageGiftStarsAction{
                Currency: "USD", Amount: domain.GiftTonUsdCents(crypto), Stars: amount,
                CryptoCurrency: "TON", CryptoAmount: crypto, TransactionID: transactionID}}
}

// validateGrantSender (раунд 55) — отправителем «неизвестного пользователя»
// может быть только аккаунт с флагом service_account. Без ридера разрешён
// только 777000 (консервативный fallback для изолированных тестовых сборок).
func (s *Service) validateGrantSender(ctx context.Context, txType domain.AdminGrantTransactionType, senderID int64) error {
        if txType != domain.AdminGrantTxTelegram && senderID != domain.OfficialSystemUserID {
                return fmt.Errorf("sender_user_id is only supported for the telegram transaction type")
        }
        if senderID == domain.OfficialSystemUserID {
                return nil
        }
        if s.serviceAccounts == nil {
                return fmt.Errorf("sender_user_id must be a service_account-flagged account")
        }
        flagged, err := s.serviceAccounts.ServiceAccount(ctx, senderID)
        if err != nil {
                return err
        }
        if !flagged {
                return fmt.Errorf("sender_user_id %d is not a service_account-flagged account", senderID)
        }
        return nil
}

func (s *Service) SetVerified(ctx context.Context, req SetVerifiedRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if domain.IsSystemUserID(req.UserID) && !req.Verified {
                return CommandResult{}, fmt.Errorf("system user verification cannot be removed")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetVerified, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "previous_verified": u.Verified,
                        "new_verified":      req.Verified,
                        "would_change":      u.Verified != req.Verified,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.SetVerified(ctx, req.UserID, req.Verified)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_verified"] = updated.Verified
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "verified updated", Details: details}, nil
        })
}

// SetUserFlags sets or clears the scam/fake moderation flags on a user (bots
// reuse the same path). Both flags are applied together from the desired state.
func (s *Service) SetUserFlags(ctx context.Context, req SetUserFlagsRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        if req.Scam && req.Fake {
                return CommandResult{}, domain.ErrPeerModerationFlagsInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetUserFlags, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "previous_scam": u.Scam, "previous_fake": u.Fake,
                        "new_scam": req.Scam, "new_fake": req.Fake,
                        "would_change": u.Scam != req.Scam || u.Fake != req.Fake,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.SetScamFake(ctx, req.UserID, req.Scam, req.Fake)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_scam"] = updated.Scam
                details["updated_fake"] = updated.Fake
                if err := s.notifyUserModerationFlagsChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "user flags updated", Details: details}, nil
        })
}

// SetSupport sets or clears the official-support flag on a user.
func (s *Service) SetSupport(ctx context.Context, req SetSupportRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetSupport, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{"previous_support": u.Support, "new_support": req.Support, "would_change": u.Support != req.Support}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.SetSupport(ctx, req.UserID, req.Support)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_support"] = updated.Support
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "support updated", Details: details}, nil
        })
}

// SetServiceAccount выставляет/снимает флаг service_account (миграция 0200):
// служебные аккаунты и боты не получают подарки (USER_GIFT_UNAVAILABLE /
// PEER_ID_INVALID), но сами свободно дарят подарки другим служебным аккаунтам
// и даже ботам. Флаг не связан с support.
func (s *Service) SetServiceAccount(ctx context.Context, req SetServiceAccountRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetServiceAccount, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                previous, err := s.usersSetServiceAccountIfAvailable(ctx, req.UserID, req.ServiceAccount)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"previous_service_account": previous, "new_service_account": req.ServiceAccount}
                if req.DryRun {
                        details["would_change"] = previous != req.ServiceAccount
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                if err := s.notifyUserChanged(ctx, u); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "service_account updated", Details: details}, nil
        })
}

// usersSetServiceAccountIfAvailable применяет флаг и возвращает прежнее
// значение; store без чтения флага (legacy-подделка) даёт false.
func (s *Service) usersSetServiceAccountIfAvailable(ctx context.Context, userID int64, service bool) (bool, error) {
        previous := false
        if flagReader, ok := any(s.users).(interface {
                ServiceAccount(ctx context.Context, userID int64) (bool, error)
        }); ok {
                if v, err := flagReader.ServiceAccount(ctx, userID); err == nil {
                        previous = v
                }
        }
        if err := s.users.SetServiceAccount(ctx, userID, service); err != nil {
                return previous, err
        }
        return previous, nil
}

// SetFactchecker выставляет/снимает флаг factchecker (миграция 0214, раунд 64):
// право управления факт-чеками постов каналов (messages.editFactCheck /
// messages.deleteFactCheck; appConfig.can_edit_factcheck гейтит клиентский UI).
// Ботам для управления факт-чеками дополнительно требуется service_account —
// правило применяется в users.CanEditFactChecks, админ-переключатель флага
// от него не зависит. Флаг не связан с support/service_account.
func (s *Service) SetFactchecker(ctx context.Context, req SetFactcheckerRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetFactchecker, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                previous, err := s.usersSetFactcheckerIfAvailable(ctx, req.UserID, req.Factchecker)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"previous_factchecker": previous, "new_factchecker": req.Factchecker}
                if req.DryRun {
                        details["would_change"] = previous != req.Factchecker
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                if err := s.notifyUserChanged(ctx, u); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "factchecker updated", Details: details}, nil
        })
}

// usersSetFactcheckerIfAvailable применяет флаг и возвращает прежнее
// значение; store без чтения флага (legacy-подделка) даёт false.
func (s *Service) usersSetFactcheckerIfAvailable(ctx context.Context, userID int64, factchecker bool) (bool, error) {
        previous := false
        if flagReader, ok := any(s.users).(interface {
                Factchecker(ctx context.Context, userID int64) (bool, error)
        }); ok {
                if v, err := flagReader.Factchecker(ctx, userID); err == nil {
                        previous = v
                }
        }
        if err := s.users.SetFactchecker(ctx, userID, factchecker); err != nil {
                return previous, err
        }
        return previous, nil
}

func collectibleAttrPresent(attrs []domain.StarGiftCollectibleAttribute, id int64) bool {
        for _, attr := range attrs {
                if attr.ID == id {
                        return true
                }
        }
        return false
}

// GiveGift grants a catalog gift to a recipient (user or channel) from the
// official system account 777000 without charging any Stars. Delivery reuses
// the standard gift path via the GiftGranter dependency.
func (s *Service) GiveGift(ctx context.Context, req GiveGiftRequest) (CommandResult, error) {
        if req.GiftID <= 0 {
                return CommandResult{}, fmt.Errorf("gift_id is required")
        }
        if (req.UserID > 0) == (req.ChannelID > 0) {
                return CommandResult{}, fmt.Errorf("exactly one of user_id or channel_id is required")
        }
        if s == nil || s.giftGranter == nil {
                return CommandResult{}, fmt.Errorf("gift granter dependency is not configured")
        }
        sender := req.SenderUserID
        if sender <= 0 {
                sender = domain.OfficialSystemUserID
        }
        if sender != domain.OfficialSystemUserID {
                return CommandResult{}, fmt.Errorf("gift sender must be the official system account")
        }
        req.Message = strings.TrimSpace(req.Message)
        if len([]rune(req.Message)) > 128 {
                return CommandResult{}, fmt.Errorf("gift message must be <= 128 characters")
        }
        var recipient domain.Peer
        if req.ChannelID > 0 {
                recipient = domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        } else {
                recipient = domain.Peer{Type: domain.PeerTypeUser, ID: req.UserID}
        }
        if req.Upgrade && recipient.Type != domain.PeerTypeUser {
                return CommandResult{}, fmt.Errorf("upgraded gift delivery is supported for user recipients only")
        }
        if !req.Upgrade && (req.ModelAttributeID > 0 || req.PatternAttributeID > 0 || req.BackdropAttributeID > 0) {
                return CommandResult{}, fmt.Errorf("collectible attributes require upgrade")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionGiveGift, req.UserID, recipient, req, func() (CommandResult, error) {
                details := map[string]any{
                        "sender_user_id": sender,
                        "gift_id":        req.GiftID,
                        "recipient_type": string(recipient.Type),
                        "recipient_id":   recipient.ID,
                        "hide_name":      req.HideName,
                        "upgrade":        req.Upgrade,
                }
                if req.Message != "" {
                        details["message"] = req.Message
                }
                if s.gifts != nil {
                        gift, found, err := s.gifts.GiftByID(ctx, req.GiftID)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        if !found {
                                return CommandResult{}, fmt.Errorf("gift %d not found", req.GiftID)
                        }
                        details["gift_title"] = gift.Title
                        details["gift_stars"] = gift.Stars
                        if req.Upgrade {
                                preview, ok, err := s.gifts.CollectiblePreview(ctx, req.GiftID)
                                if err != nil {
                                        return CommandResult{}, err
                                }
                                if !ok || preview.UpgradeStars <= 0 {
                                        return CommandResult{}, fmt.Errorf("gift %d has no published collectible upgrade", req.GiftID)
                                }
                                if preview.Issued >= preview.SupplyTotal {
                                        return CommandResult{}, fmt.Errorf("gift %d collectible supply is exhausted", req.GiftID)
                                }
                                if req.ModelAttributeID > 0 && !collectibleAttrPresent(preview.Models, req.ModelAttributeID) {
                                        return CommandResult{}, fmt.Errorf("model attribute %d is not part of gift %d", req.ModelAttributeID, req.GiftID)
                                }
                                if req.PatternAttributeID > 0 && !collectibleAttrPresent(preview.Patterns, req.PatternAttributeID) {
                                        return CommandResult{}, fmt.Errorf("pattern attribute %d is not part of gift %d", req.PatternAttributeID, req.GiftID)
                                }
                                if req.BackdropAttributeID > 0 && !collectibleAttrPresent(preview.Backdrops, req.BackdropAttributeID) {
                                        return CommandResult{}, fmt.Errorf("backdrop attribute %d is not part of gift %d", req.BackdropAttributeID, req.GiftID)
                                }
                                details["collectible_supply_total"] = preview.SupplyTotal
                                details["collectible_issued"] = preview.Issued
                                if req.ModelAttributeID > 0 {
                                        details["model_attribute_id"] = req.ModelAttributeID
                                }
                                if req.PatternAttributeID > 0 {
                                        details["pattern_attribute_id"] = req.PatternAttributeID
                                }
                                if req.BackdropAttributeID > 0 {
                                        details["backdrop_attribute_id"] = req.BackdropAttributeID
                                }
                        }
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                if err := s.giftGranter.AdminGrantStarGift(ctx, domain.AdminStarGiftGrant{
                        SenderID:            sender,
                        Recipient:           recipient,
                        GiftID:              req.GiftID,
                        HideName:            req.HideName,
                        Message:             req.Message,
                        Upgrade:             req.Upgrade,
                        CommandKey:          "admin-gift:" + req.CommandID,
                        ModelAttributeID:    req.ModelAttributeID,
                        PatternAttributeID:  req.PatternAttributeID,
                        BackdropAttributeID: req.BackdropAttributeID,
                }); err != nil {
                        return CommandResult{}, err
                }
                msg := "gift granted"
                if req.Upgrade {
                        msg = "collectible gift granted"
                }
                return CommandResult{Message: msg, Details: details}, nil
        })
}

// SetUsername force-sets or clears (empty) a user/bot username. Format and
// availability are validated by the users service.
func (s *Service) SetUsername(ctx context.Context, req SetUsernameRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        username := strings.TrimSpace(strings.TrimPrefix(req.Username, "@"))
        req.Username = username
        return s.runCommand(ctx, req.CommandMeta, ActionSetUsername, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{"previous_username": u.Username, "new_username": username}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.UpdateUsername(ctx, req.UserID, username)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_username"] = updated.Username
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "username updated", Details: details}, nil
        })
}

func (s *Service) SetProfile(ctx context.Context, req SetProfileRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if domain.IsSystemUserID(req.UserID) {
                return CommandResult{}, fmt.Errorf("system user profile cannot be changed")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        req.FirstName = strings.TrimSpace(req.FirstName)
        req.LastName = strings.TrimSpace(req.LastName)
        return s.runCommand(ctx, req.CommandMeta, ActionSetProfile, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "previous_first_name": u.FirstName,
                        "previous_last_name":  u.LastName,
                        "new_first_name":      req.FirstName,
                        "new_last_name":       req.LastName,
                        "would_change":        u.FirstName != req.FirstName || u.LastName != req.LastName,
                }
                if req.DryRun {
                        return CommandResult{Message: "profile update validated", Details: details}, nil
                }
                updated, err := s.users.UpdateProfile(ctx, req.UserID, domain.UserProfileUpdate{
                        FirstName: req.FirstName, HasFirstName: true,
                        LastName: req.LastName, HasLastName: true,
                })
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "profile updated", Details: details}, nil
        })
}

func (s *Service) SetPhone(ctx context.Context, req SetPhoneRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        req.Phone = domain.NormalizePhone(req.Phone)
        if !domain.ValidPhone(req.Phone) {
                return CommandResult{}, domain.ErrPhoneNumberInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetPhone, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                if u.Bot || domain.IsSystemUserID(u.ID) {
                        return CommandResult{}, domain.ErrPhoneChangeForbidden
                }
                details := map[string]any{
                        "previous_phone": u.Phone,
                        "new_phone":      req.Phone,
                        "would_change":   u.Phone != req.Phone,
                }
                if req.DryRun {
                        return CommandResult{Message: "phone update validated", Details: details}, nil
                }
                updated, err := s.users.SetPhone(ctx, req.UserID, req.Phone)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["changed"] = u.Phone != updated.Phone
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "phone updated", Details: details}, nil
        })
}

func (s *Service) SetLoginEmail(ctx context.Context, req SetLoginEmailRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil || s.account == nil {
                return CommandResult{}, fmt.Errorf("admin account dependencies are not configured")
        }
        req.Email = strings.TrimSpace(req.Email)
        if req.Email != "" && !s.account.ValidLoginEmail(req.Email) {
                return CommandResult{}, domain.ErrEmailInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetLoginEmail, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                if u.Bot || domain.IsSystemUserID(u.ID) {
                        return CommandResult{}, domain.ErrEmailInvalid
                }
                previous, _, err := s.account.LoginEmail(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{
                        "previous_login_email": previous,
                        "new_login_email":      req.Email,
                        "would_change":         !strings.EqualFold(previous, req.Email),
                }
                if req.DryRun {
                        return CommandResult{Message: "login email update validated", Details: details}, nil
                }
                if req.Email == "" {
                        err = s.account.ClearLoginEmail(ctx, req.UserID)
                } else {
                        err = s.account.SetLoginEmail(ctx, req.UserID, req.Email)
                }
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                message := "login email updated"
                if req.Email == "" {
                        message = "login email cleared"
                }
                return CommandResult{Message: message, Details: details}, nil
        })
}

const MaxAccountAvatarBytes = 4 << 20

func (s *Service) SetAccountAvatar(ctx context.Context, req SetAccountAvatarRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if domain.IsSystemUserID(req.UserID) {
                return CommandResult{}, fmt.Errorf("system user avatar cannot be changed")
        }
        if s == nil || s.users == nil || s.photos == nil {
                return CommandResult{}, fmt.Errorf("admin avatar dependencies are not configured")
        }
        if len(req.Data) == 0 || len(req.Data) > MaxAccountAvatarBytes || !s.photos.ValidateAvatarUpload(req.Data) {
                return CommandResult{}, domain.ErrPhotoInvalid
        }
        digest := sha256.Sum256(req.Data)
        req.ContentSHA256 = hex.EncodeToString(digest[:])
        return s.runCommand(ctx, req.CommandMeta, ActionSetAccountAvatar, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                u, found, err := s.users.AdminUser(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                if !found {
                        return CommandResult{}, domain.ErrUserNotFound
                }
                details := map[string]any{
                        "file_name":      req.FileName,
                        "bytes":          len(req.Data),
                        "content_sha256": req.ContentSHA256,
                        "bot":            u.Bot,
                }
                if req.DryRun {
                        return CommandResult{Message: "avatar update validated", Details: details}, nil
                }
                photo, err := s.photos.CreateAvatarFromBytes(ctx, req.Data)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                if _, found, err := s.photos.SetCurrentProfilePhotoKind(ctx, domain.PeerTypeUser, req.UserID, domain.ProfilePhotoKindProfile, photo.ID, int(s.now().Unix())); err != nil {
                        return CommandResult{Details: details}, err
                } else if !found {
                        return CommandResult{Details: details}, domain.ErrPhotoInvalid
                }
                details["photo_id"] = strconv.FormatInt(photo.ID, 10)
                if err := s.notifyUserChanged(ctx, u); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "avatar updated", Details: details}, nil
        })
}

// SetUserColor force-sets or clears a user's name/profile color.
func (s *Service) SetUserColor(ctx context.Context, req SetUserColorRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        color := domain.PeerColor{HasColor: req.HasColor, Color: req.Color, BackgroundEmojiID: req.BackgroundEmojiID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetUserColor, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"for_profile": req.ForProfile, "has_color": req.HasColor, "color": req.Color}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.UpdateColor(ctx, req.UserID, req.ForProfile, color)
                if err != nil {
                        return CommandResult{}, err
                }
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "user color updated", Details: details}, nil
        })
}

// SetUserEmojiStatus force-sets or clears (document_id=0) a user's emoji status.
func (s *Service) SetUserEmojiStatus(ctx context.Context, req SetUserEmojiStatusRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.users == nil {
                return CommandResult{}, fmt.Errorf("admin user dependency is not configured")
        }
        status := domain.UserEmojiStatus{DocumentID: req.DocumentID, Until: req.Until}
        return s.runCommand(ctx, req.CommandMeta, ActionSetUserEmojiStatus, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"document_id": strconv.FormatInt(req.DocumentID, 10), "until": req.Until}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.users.UpdateEmojiStatus(ctx, req.UserID, status)
                if err != nil {
                        return CommandResult{}, err
                }
                if err := s.notifyUserChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "user emoji status updated", Details: details}, nil
        })
}

// CreateBot provisions a new bot account owned by ownerUserID. The dry-run stage
// only validates the display name and username; the confirm stage creates the
// users+bots rows and returns the freshly minted token in the result details so
// the operator can copy it once.
func (s *Service) CreateBot(ctx context.Context, req CreateBotRequest) (CommandResult, error) {
        if s == nil || s.bots == nil {
                return CommandResult{}, fmt.Errorf("admin bot dependency is not configured")
        }
        if req.OwnerUserID <= 0 {
                return CommandResult{}, fmt.Errorf("owner_user_id is required")
        }
        name := strings.TrimSpace(req.Name)
        if name == "" || len([]rune(name)) > domain.MaxBotNameLength {
                return CommandResult{}, domain.ErrBotNameInvalid
        }
        username := strings.TrimSpace(strings.TrimPrefix(req.Username, "@"))
        if !domain.ValidBotUsername(username) {
                return CommandResult{}, domain.ErrBotUsernameInvalid
        }
        req.Name = name
        req.Username = username
        return s.runCommand(ctx, req.CommandMeta, ActionCreateBot, req.OwnerUserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "owner_user_id": req.OwnerUserID,
                        "name":          name,
                        "username":      username,
                }
                if req.DryRun {
                        return CommandResult{Message: "bot creation validated", Details: details}, nil
                }
                bot, token, err := s.bots.CreateBot(ctx, req.OwnerUserID, name, username)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["bot_user_id"] = bot.ID
                if err := s.notifyUserChanged(ctx, bot); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{
                        Message:          "bot created",
                        Details:          details,
                        transientDetails: map[string]any{"token": token},
                }, nil
        })
}

// CreateBroadcast records only the durable campaign. Recipient enumeration and
// delivery are handled by the bounded background worker.
func (s *Service) CreateBroadcast(ctx context.Context, req CreateBroadcastRequest) (CommandResult, error) {
        if s == nil || s.broadcast == nil {
                return CommandResult{}, fmt.Errorf("admin broadcast dependency is not configured")
        }
        mode := domain.BroadcastTargetMode(strings.TrimSpace(req.TargetMode))
        return s.runCommand(ctx, req.CommandMeta, ActionCreateBroadcast, 0, domain.Peer{}, req, func() (CommandResult, error) {
                count, err := s.broadcast.Preview(ctx, req.Message, mode, req.UserIDs)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{
                        "target_mode":     string(mode),
                        "recipient_count": count,
                        "message_preview": truncateBroadcastPreview(req.Message),
                }
                if req.DryRun {
                        return CommandResult{Message: "broadcast validated", Details: details}, nil
                }
                created, err := s.broadcast.Create(ctx, req.Message, mode, req.UserIDs, req.Actor)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["broadcast_id"] = created.ID
                details["recipient_count"] = created.TargetCount
                return CommandResult{Message: "broadcast created", Details: details}, nil
        })
}

func truncateBroadcastPreview(message string) string {
        runes := []rune(strings.TrimSpace(message))
        if len(runes) <= 120 {
                return string(runes)
        }
        return string(runes[:120]) + "…"
}

// SetBotPopularity (раунд 56) — настройка популярности бота: месячная
// аудитория (число пользователей бота в месяц) и флаг is_popular_bot, при
// активации которого бот отображается клиенту в списке популярных ботов
// (bots.getPopularAppBots). Системные боты отклоняются.
func (s *Service) SetBotPopularity(ctx context.Context, req SetBotPopularityRequest) (CommandResult, error) {
        if s == nil || s.bots == nil {
                return CommandResult{}, fmt.Errorf("admin bot dependency is not configured")
        }
        if req.BotUserID <= 0 {
                return CommandResult{}, fmt.Errorf("bot_user_id is required")
        }
        if req.MonthlyUsers < 0 {
                return CommandResult{}, fmt.Errorf("monthly_users must be >= 0")
        }
        if domain.IsSystemUserID(req.BotUserID) {
                return CommandResult{}, fmt.Errorf("system bots cannot be marked popular")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetBotPopularity, req.BotUserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "bot_user_id":    req.BotUserID,
                        "monthly_users":  req.MonthlyUsers,
                        "is_popular_bot": req.Popular,
                        "would_update":   true,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                version, err := s.bots.SetBotPopularity(ctx, req.BotUserID, req.MonthlyUsers, req.Popular)
                if err != nil {
                        return CommandResult{}, err
                }
                details["version"] = version
                return CommandResult{Message: "bot popularity updated", Details: details}, nil
        })
}

// DeleteBot permanently removes a user-created bot. The dry-run stage verifies
// the target is a non-system bot; the confirm stage tombstones the account and
// invalidates its token. System bots are rejected outright.
func (s *Service) DeleteBot(ctx context.Context, req DeleteBotRequest) (CommandResult, error) {
        if s == nil || s.bots == nil {
                return CommandResult{}, fmt.Errorf("admin bot dependency is not configured")
        }
        if req.BotUserID <= 0 {
                return CommandResult{}, fmt.Errorf("bot_user_id is required")
        }
        if domain.IsSystemUserID(req.BotUserID) {
                return CommandResult{}, fmt.Errorf("system bots cannot be deleted")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeleteBot, req.BotUserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"bot_user_id": req.BotUserID}
                if s.users != nil {
                        u, found, err := s.users.AdminUser(ctx, req.BotUserID)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        if !found || !u.Bot {
                                return CommandResult{}, domain.ErrBotNotFound
                        }
                        details["username"] = u.Username
                        details["name"] = u.FirstName
                }
                if req.DryRun {
                        return CommandResult{Message: "bot deletion validated", Details: details}, nil
                }
                deleted, err := s.bots.DeleteBot(ctx, req.BotUserID)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["deleted"] = true
                if err := s.notifyUserChanged(ctx, deleted); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "bot deleted", Details: details}, nil
        })
}

// ExportBotToken returns the current token only to this request. The secret is
// merged into the HTTP response after the persisted command result is encoded,
// so audit rows and completed-command replay never contain it.
func (s *Service) ExportBotToken(ctx context.Context, req ExportBotTokenRequest) (CommandResult, error) {
        if s == nil || s.bots == nil {
                return CommandResult{}, fmt.Errorf("admin bot dependency is not configured")
        }
        if req.BotUserID <= 0 {
                return CommandResult{}, fmt.Errorf("bot_user_id is required")
        }
        if domain.IsSystemUserID(req.BotUserID) {
                return CommandResult{}, fmt.Errorf("system bots have no exportable token")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionExportBotToken, req.BotUserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"bot_user_id": req.BotUserID}
                if req.DryRun {
                        return CommandResult{Message: "token export validated", Details: details}, nil
                }
                token, err := s.bots.AdminExportBotToken(ctx, req.BotUserID)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                return CommandResult{
                        Message:          "token exported",
                        Details:          details,
                        transientDetails: map[string]any{"token": token},
                }, nil
        })
}

// MintCollectibleUsername creates a collectible username asset and optionally
// assigns it in the same command. Shape validation runs before the command is
// journalled; occupancy is checked inside it, so a dry-run reports a taken name
// without minting and a replay of a completed command stays idempotent.
func (s *Service) MintCollectibleUsername(ctx context.Context, req MintCollectibleUsernameRequest) (CommandResult, error) {
        if s == nil || s.usernames == nil {
                return CommandResult{}, fmt.Errorf("admin collectible username dependency is not configured")
        }
        req.Username = domain.NormalizeUsername(req.Username)
        if !domain.ValidCollectibleUsername(req.Username) {
                return CommandResult{}, codedError(CodeUsernameInvalid, domain.ErrUsernameInvalid)
        }
        owner, err := collectibleOwnerPeer(req.OwnerUserID, req.OwnerChannelID)
        if err != nil {
                return CommandResult{}, err
        }
        req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
        req.CryptoCurrency = strings.ToUpper(strings.TrimSpace(req.CryptoCurrency))
        if err := domain.ValidateCollectibleAmounts(req.Currency, req.Amount, req.CryptoCurrency, req.CryptoAmount); err != nil {
                return CommandResult{}, codedError(CodeCollectibleCurrencyInvalid, err)
        }
        req.URL = strings.TrimSpace(req.URL)
        if len(req.URL) > domain.MaxCollectibleUsernameURLLength {
                return CommandResult{}, fmt.Errorf("url must be <= %d bytes", domain.MaxCollectibleUsernameURLLength)
        }
        purchase, err := collectiblePurchaseDate(req.PurchaseDate, s.now)
        if err != nil {
                return CommandResult{}, err
        }
        req.PurchaseDate = purchase.Unix()
        return s.runCommand(ctx, req.CommandMeta, ActionMintCollectibleUsername, req.OwnerUserID, owner, req, func() (CommandResult, error) {
                details := map[string]any{
                        "username":        req.Username,
                        "owner_type":      string(owner.Type),
                        "owner_id":        strconv.FormatInt(owner.ID, 10),
                        "currency":        req.Currency,
                        "amount":          strconv.FormatInt(req.Amount, 10),
                        "crypto_currency": req.CryptoCurrency,
                        "crypto_amount":   strconv.FormatInt(req.CryptoAmount, 10),
                        "purchase_date":   purchase.Format(time.RFC3339),
                        "url":             req.URL,
                }
                existing, err := s.usernames.Collectible(ctx, req.Username)
                switch {
                case err == nil:
                        details["existing_collectible_id"] = strconv.FormatInt(existing.ID, 10)
                        details["existing_status"] = string(existing.Status)
                        return CommandResult{Details: details}, codedError(CodeUsernameOccupied, domain.ErrUsernameOccupied)
                case !errors.Is(err, domain.ErrCollectibleUsernameNotFound):
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                if req.DryRun {
                        return CommandResult{Message: "collectible username mint validated", Details: details}, nil
                }
                asset, created, err := s.usernames.Mint(ctx, domain.MintCollectibleUsernameRequest{
                        Username:       req.Username,
                        Owner:          owner,
                        PurchaseDate:   purchase,
                        Currency:       req.Currency,
                        Amount:         req.Amount,
                        CryptoCurrency: req.CryptoCurrency,
                        CryptoAmount:   req.CryptoAmount,
                        URL:            req.URL,
                        Actor:          req.Actor,
                        Reason:         req.Reason,
                        CommandKey:     "admin-collectible-mint:" + req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["collectible_id"] = strconv.FormatInt(asset.ID, 10)
                details["status"] = string(asset.Status)
                details["url"] = asset.URL
                details["created"] = created
                message := "collectible username minted"
                if !created {
                        message = "collectible username mint replayed"
                }
                return CommandResult{Message: message, Details: details}, nil
        })
}

// TransferCollectibleUsername moves an asset to a new holder. The asset must
// exist and must not be burned; the store keeps the move atomic with the
// receiving peer's username registry row.
func (s *Service) TransferCollectibleUsername(ctx context.Context, req TransferCollectibleUsernameRequest) (CommandResult, error) {
        if s == nil || s.usernames == nil {
                return CommandResult{}, fmt.Errorf("admin collectible username dependency is not configured")
        }
        req.Username = domain.NormalizeUsername(req.Username)
        if !domain.ValidCollectibleUsername(req.Username) {
                return CommandResult{}, codedError(CodeUsernameInvalid, domain.ErrUsernameInvalid)
        }
        to, err := collectibleOwnerPeer(req.ToUserID, req.ToChannelID)
        if err != nil {
                return CommandResult{}, err
        }
        if to.Type == "" {
                return CommandResult{}, fmt.Errorf("exactly one of to_user_id or to_channel_id is required")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionTransferCollectibleUsername, req.ToUserID, to, req, func() (CommandResult, error) {
                details := map[string]any{
                        "username": req.Username,
                        "to_type":  string(to.Type),
                        "to_id":    strconv.FormatInt(to.ID, 10),
                }
                asset, err := s.usernames.Collectible(ctx, req.Username)
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["collectible_id"] = strconv.FormatInt(asset.ID, 10)
                details["previous_status"] = string(asset.Status)
                details["previous_owner_type"] = string(asset.Owner.Type)
                details["previous_owner_id"] = strconv.FormatInt(asset.Owner.ID, 10)
                details["transfer_count"] = asset.TransferCount
                if asset.Status == domain.CollectibleUsernameStatusBurned {
                        return CommandResult{Details: details}, codedError(CodeCollectibleBurned, domain.ErrCollectibleUsernameBurned)
                }
                details["would_change"] = !asset.Owned() || asset.Owner != to
                if req.DryRun {
                        return CommandResult{Message: "collectible username transfer validated", Details: details}, nil
                }
                updated, changed, err := s.usernames.Transfer(ctx, domain.TransferCollectibleUsernameRequest{
                        Username:   req.Username,
                        To:         to,
                        Actor:      req.Actor,
                        Reason:     req.Reason,
                        CommandKey: "admin-collectible-transfer:" + req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["status"] = string(updated.Status)
                details["owner_type"] = string(updated.Owner.Type)
                details["owner_id"] = strconv.FormatInt(updated.Owner.ID, 10)
                details["changed"] = changed
                message := "collectible username transferred"
                if !changed {
                        message = "collectible username transfer was a no-op"
                }
                return CommandResult{Message: message, Details: details}, nil
        })
}

// RevokeCollectibleUsername returns an asset to the operator vault, or burns it
// permanently when Burn is set. Revoking an asset nobody holds is rejected:
// there is nothing to take back, and a silent no-op would read as success.
func (s *Service) RevokeCollectibleUsername(ctx context.Context, req RevokeCollectibleUsernameRequest) (CommandResult, error) {
        if s == nil || s.usernames == nil {
                return CommandResult{}, fmt.Errorf("admin collectible username dependency is not configured")
        }
        req.Username = domain.NormalizeUsername(req.Username)
        if !domain.ValidCollectibleUsername(req.Username) {
                return CommandResult{}, codedError(CodeUsernameInvalid, domain.ErrUsernameInvalid)
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRevokeCollectibleUsername, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"username": req.Username, "burn": req.Burn}
                asset, err := s.usernames.Collectible(ctx, req.Username)
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["collectible_id"] = strconv.FormatInt(asset.ID, 10)
                details["previous_status"] = string(asset.Status)
                details["previous_owner_type"] = string(asset.Owner.Type)
                details["previous_owner_id"] = strconv.FormatInt(asset.Owner.ID, 10)
                if asset.Status == domain.CollectibleUsernameStatusBurned {
                        return CommandResult{Details: details}, codedError(CodeCollectibleBurned, domain.ErrCollectibleUsernameBurned)
                }
                if !req.Burn && !asset.Owned() {
                        return CommandResult{Details: details}, codedError(CodeCollectibleNotOwned, domain.ErrCollectibleUsernameNotOwned)
                }
                if req.DryRun {
                        return CommandResult{Message: "collectible username revoke validated", Details: details}, nil
                }
                updated, changed, err := s.usernames.Revoke(ctx, domain.RevokeCollectibleUsernameRequest{
                        Username:   req.Username,
                        Burn:       req.Burn,
                        Actor:      req.Actor,
                        Reason:     req.Reason,
                        CommandKey: "admin-collectible-revoke:" + req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["status"] = string(updated.Status)
                details["changed"] = changed
                message := "collectible username returned to vault"
                if req.Burn {
                        message = "collectible username burned"
                }
                return CommandResult{Message: message, Details: details}, nil
        })
}

// DeleteCollectibleUsername erases the asset and its provenance, releasing the
// name. Because the history disappears with the record, the command journal is
// the only remaining trace: the details below are captured before the delete so
// the entry still says what was removed and from whom.
func (s *Service) DeleteCollectibleUsername(ctx context.Context, req DeleteCollectibleUsernameRequest) (CommandResult, error) {
        if s == nil || s.usernames == nil {
                return CommandResult{}, fmt.Errorf("admin collectible username dependency is not configured")
        }
        req.Username = domain.NormalizeUsername(req.Username)
        if !domain.ValidCollectibleUsername(req.Username) {
                return CommandResult{}, codedError(CodeUsernameInvalid, domain.ErrUsernameInvalid)
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeleteCollectibleUsername, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"username": req.Username}
                asset, err := s.usernames.Collectible(ctx, req.Username)
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["collectible_id"] = strconv.FormatInt(asset.ID, 10)
                details["previous_status"] = string(asset.Status)
                details["previous_owner_type"] = string(asset.Owner.Type)
                details["previous_owner_id"] = strconv.FormatInt(asset.Owner.ID, 10)
                details["transfer_count"] = asset.TransferCount
                details["currency"] = asset.Currency
                details["amount"] = strconv.FormatInt(asset.Amount, 10)
                if asset.Status == domain.CollectibleUsernameStatusBurned {
                        // Only live assets can be deleted; burned rows are history and are
                        // released by re-issuing the name instead.
                        return CommandResult{Details: details}, codedError(CodeCollectibleBurned, domain.ErrCollectibleUsernameBurned)
                }
                if req.DryRun {
                        return CommandResult{Message: "collectible username delete validated", Details: details}, nil
                }
                deleted, err := s.usernames.Delete(ctx, domain.DeleteCollectibleUsernameRequest{
                        Username:   req.Username,
                        Actor:      req.Actor,
                        Reason:     req.Reason,
                        CommandKey: "admin-collectible-delete:" + req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, collectibleUsernameError(err)
                }
                details["deleted"] = deleted
                if !deleted {
                        return CommandResult{Message: "collectible username already absent", Details: details}, nil
                }
                return CommandResult{Message: "collectible username deleted", Details: details}, nil
        })
}

func (s *Service) CollectiblePhones(ctx context.Context, filter domain.CollectiblePhoneFilter) ([]domain.CollectiblePhone, error) {
        if s == nil || s.collectiblePhones == nil {
                return nil, fmt.Errorf("collectible phone dependency is not configured")
        }
        return s.collectiblePhones.ListCollectiblePhones(ctx, filter)
}

func (s *Service) CollectiblePhoneByID(ctx context.Context, id int64) (domain.CollectiblePhone, error) {
        if s == nil || s.collectiblePhones == nil {
                return domain.CollectiblePhone{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        return s.collectiblePhones.CollectiblePhoneByID(ctx, id)
}

func (s *Service) CollectiblePhoneTransfers(ctx context.Context, id int64, limit int) ([]domain.CollectiblePhoneTransfer, error) {
        if s == nil || s.collectiblePhones == nil {
                return nil, fmt.Errorf("collectible phone dependency is not configured")
        }
        return s.collectiblePhones.CollectiblePhoneTransfers(ctx, id, limit)
}

func (s *Service) MintCollectiblePhone(ctx context.Context, req MintCollectiblePhoneRequest) (CommandResult, error) {
        if s == nil || s.collectiblePhones == nil {
                return CommandResult{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        req.Phone = domain.NormalizeCollectiblePhone(req.Phone)
        if req.Tier == "" {
                req.Tier = domain.CollectiblePhoneTierStandard
        }
        req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
        if req.Currency == "" {
                req.Currency = domain.CollectibleCurrencyUSD
        }
        req.CryptoCurrency = strings.ToUpper(strings.TrimSpace(req.CryptoCurrency))
        purchase, err := collectiblePurchaseDate(req.PurchaseDate, s.now)
        if err != nil {
                return CommandResult{}, err
        }
        domainReq := domain.MintCollectiblePhoneRequest{Phone: req.Phone, Tier: req.Tier, OwnerUserID: req.OwnerUserID, PurchaseDate: purchase,
                Currency: req.Currency, Amount: req.Amount, CryptoCurrency: req.CryptoCurrency, CryptoAmount: req.CryptoAmount, URL: strings.TrimSpace(req.URL), Actor: req.Actor, Reason: req.Reason}
        if err := domainReq.Validate(); err != nil {
                return CommandResult{}, err
        }
        return s.runCommand(ctx, req.CommandMeta, ActionMintCollectiblePhone, req.OwnerUserID, domain.Peer{Type: domain.PeerTypeUser, ID: req.OwnerUserID}, req, func() (CommandResult, error) {
                details := map[string]any{"phone": req.Phone, "tier": string(req.Tier), "owner_user_id": strconv.FormatInt(req.OwnerUserID, 10), "currency": req.Currency, "amount": strconv.FormatInt(req.Amount, 10)}
                if _, err := s.collectiblePhones.CollectiblePhone(ctx, req.Phone); err == nil {
                        return CommandResult{Details: details}, domain.ErrCollectiblePhoneInvalid
                } else if !errors.Is(err, domain.ErrCollectiblePhoneNotFound) {
                        return CommandResult{Details: details}, err
                }
                if req.DryRun {
                        return CommandResult{Message: "collectible phone mint validated", Details: details}, nil
                }
                domainReq.CommandKey = "admin-collectible-phone-mint:" + req.CommandID
                a, created, err := s.collectiblePhones.MintCollectiblePhone(ctx, domainReq)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["collectible_id"] = strconv.FormatInt(a.ID, 10)
                details["created"] = created
                details["status"] = string(a.Status)
                s.notifyCollectiblePhoneOwners(ctx, 0, a.OwnerUserID)
                return CommandResult{Message: "collectible phone minted", Details: details}, nil
        })
}

func (s *Service) UpdateCollectiblePhonePrice(ctx context.Context, req UpdateCollectiblePhonePriceRequest) (CommandResult, error) {
        if s == nil || s.collectiblePhones == nil {
                return CommandResult{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        req.Phone = domain.NormalizeCollectiblePhone(req.Phone)
        req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
        req.CryptoCurrency = strings.ToUpper(strings.TrimSpace(req.CryptoCurrency))
        d := domain.UpdateCollectiblePhonePriceRequest{Phone: req.Phone, Currency: req.Currency, Amount: req.Amount,
                CryptoCurrency: req.CryptoCurrency, CryptoAmount: req.CryptoAmount, Actor: req.Actor, Reason: req.Reason}
        if err := d.Validate(); err != nil {
                return CommandResult{}, err
        }
        return s.runCommand(ctx, req.CommandMeta, ActionUpdateCollectiblePhonePrice, 0, domain.Peer{}, req, func() (CommandResult, error) {
                a, err := s.collectiblePhones.CollectiblePhone(ctx, req.Phone)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"phone": req.Phone, "owner_user_id": strconv.FormatInt(a.OwnerUserID, 10),
                        "currency": req.Currency, "amount": strconv.FormatInt(req.Amount, 10), "crypto_currency": req.CryptoCurrency,
                        "crypto_amount": strconv.FormatInt(req.CryptoAmount, 10)}
                if req.DryRun {
                        return CommandResult{Message: "collectible phone price update validated", Details: details}, nil
                }
                u, changed, err := s.collectiblePhones.UpdateCollectiblePhonePrice(ctx, d)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["changed"] = changed
                s.notifyCollectiblePhoneOwners(ctx, u.OwnerUserID)
                return CommandResult{Message: "collectible phone price updated", Details: details}, nil
        })
}

func (s *Service) TransferCollectiblePhone(ctx context.Context, req TransferCollectiblePhoneRequest) (CommandResult, error) {
        if s == nil || s.collectiblePhones == nil {
                return CommandResult{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        req.Phone = domain.NormalizeCollectiblePhone(req.Phone)
        d := domain.TransferCollectiblePhoneRequest{Phone: req.Phone, ToUserID: req.ToUserID, Actor: req.Actor, Reason: req.Reason}
        if err := d.Validate(); err != nil {
                return CommandResult{}, err
        }
        return s.runCommand(ctx, req.CommandMeta, ActionTransferCollectiblePhone, req.ToUserID, domain.Peer{Type: domain.PeerTypeUser, ID: req.ToUserID}, req, func() (CommandResult, error) {
                a, err := s.collectiblePhones.CollectiblePhone(ctx, req.Phone)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"phone": req.Phone, "from_user_id": strconv.FormatInt(a.OwnerUserID, 10), "to_user_id": strconv.FormatInt(req.ToUserID, 10)}
                if req.DryRun {
                        return CommandResult{Message: "collectible phone transfer validated", Details: details}, nil
                }
                d.CommandKey = "admin-collectible-phone-transfer:" + req.CommandID
                u, changed, err := s.collectiblePhones.TransferCollectiblePhone(ctx, d)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["changed"] = changed
                s.notifyCollectiblePhoneOwners(ctx, a.OwnerUserID, u.OwnerUserID)
                return CommandResult{Message: "collectible phone transferred", Details: details}, nil
        })
}

func (s *Service) RevokeCollectiblePhone(ctx context.Context, req RevokeCollectiblePhoneRequest) (CommandResult, error) {
        if s == nil || s.collectiblePhones == nil {
                return CommandResult{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        req.Phone = domain.NormalizeCollectiblePhone(req.Phone)
        d := domain.RevokeCollectiblePhoneRequest{Phone: req.Phone, Burn: req.Burn, Actor: req.Actor, Reason: req.Reason}
        if err := d.Validate(); err != nil {
                return CommandResult{}, err
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRevokeCollectiblePhone, 0, domain.Peer{}, req, func() (CommandResult, error) {
                a, err := s.collectiblePhones.CollectiblePhone(ctx, req.Phone)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"phone": req.Phone, "previous_owner_user_id": strconv.FormatInt(a.OwnerUserID, 10), "burn": req.Burn}
                if req.DryRun {
                        return CommandResult{Message: "collectible phone revoke validated", Details: details}, nil
                }
                d.CommandKey = "admin-collectible-phone-revoke:" + req.CommandID
                u, changed, err := s.collectiblePhones.RevokeCollectiblePhone(ctx, d)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["changed"] = changed
                details["status"] = string(u.Status)
                s.notifyCollectiblePhoneOwners(ctx, a.OwnerUserID, 0)
                return CommandResult{Message: "collectible phone revoked", Details: details}, nil
        })
}

func (s *Service) DeleteCollectiblePhone(ctx context.Context, req DeleteCollectiblePhoneRequest) (CommandResult, error) {
        if s == nil || s.collectiblePhones == nil {
                return CommandResult{}, fmt.Errorf("collectible phone dependency is not configured")
        }
        req.Phone = domain.NormalizeCollectiblePhone(req.Phone)
        if !domain.ValidCollectiblePhone(req.Phone) {
                return CommandResult{}, domain.ErrCollectiblePhoneInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeleteCollectiblePhone, 0, domain.Peer{}, req, func() (CommandResult, error) {
                a, err := s.collectiblePhones.CollectiblePhone(ctx, req.Phone)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{"phone": req.Phone, "previous_owner_user_id": strconv.FormatInt(a.OwnerUserID, 10)}
                if req.DryRun {
                        return CommandResult{Message: "collectible phone delete validated", Details: details}, nil
                }
                deleted, err := s.collectiblePhones.DeleteCollectiblePhone(ctx, domain.DeleteCollectiblePhoneRequest{Phone: req.Phone, Actor: req.Actor, Reason: req.Reason, CommandKey: "admin-collectible-phone-delete:" + req.CommandID})
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["deleted"] = deleted
                s.notifyCollectiblePhoneOwners(ctx, a.OwnerUserID, 0)
                return CommandResult{Message: "collectible phone deleted", Details: details}, nil
        })
}

func (s *Service) notifyCollectiblePhoneOwners(ctx context.Context, ids ...int64) {
        seen := map[int64]struct{}{}
        for _, id := range ids {
                if id <= 0 {
                        continue
                }
                if _, ok := seen[id]; ok {
                        continue
                }
                seen[id] = struct{}{}
                if u, found, err := s.users.AdminUser(ctx, id); err == nil && found {
                        _ = s.notifyUserChanged(ctx, u)
                }
        }
}

// RecomputeAccountRating rebuilds one user's composite rating from the current
// contribution signals. A dry-run only reports the stored projection, so the
// operator can see what a recompute would start from without writing.
func (s *Service) RecomputeAccountRating(ctx context.Context, req RecomputeAccountRatingRequest) (CommandResult, error) {
        if s == nil || s.rating == nil {
                return CommandResult{}, fmt.Errorf("admin account rating dependency is not configured")
        }
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRecomputeAccountRating, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"user_id": strconv.FormatInt(req.UserID, 10)}
                previous, err := s.rating.Rating(ctx, req.UserID)
                switch {
                case err == nil:
                        details["previous_found"] = true
                        details["previous_level"] = previous.Level
                        details["previous_stars"] = strconv.FormatInt(previous.Stars, 10)
                case errors.Is(err, domain.ErrAccountRatingNotFound):
                        details["previous_found"] = false
                default:
                        return CommandResult{Details: details}, accountRatingError(err)
                }
                if req.DryRun {
                        return CommandResult{Message: "account rating recompute validated", Details: details}, nil
                }
                rating, err := s.rating.Recompute(ctx, req.UserID)
                if err != nil {
                        return CommandResult{Details: details}, accountRatingError(err)
                }
                mergeAccountRatingDetails(details, rating)
                return CommandResult{Message: "account rating recomputed", Details: details}, nil
        })
}

// AdjustAccountRating moves the manual component of one user's rating by a
// signed delta and recomputes the projection so the change is visible at once.
// The command id doubles as the ledger key, so a retried command records the
// adjustment exactly once.
func (s *Service) AdjustAccountRating(ctx context.Context, req AdjustAccountRatingRequest) (CommandResult, error) {
        if s == nil || s.rating == nil {
                return CommandResult{}, fmt.Errorf("admin account rating dependency is not configured")
        }
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if req.Amount == 0 || req.Amount < -maxAccountRatingAdjustment || req.Amount > maxAccountRatingAdjustment {
                return CommandResult{}, codedError(CodeRatingAdjustmentInvalid, domain.ErrAccountRatingAdjustmentInvalid)
        }
        return s.runCommand(ctx, req.CommandMeta, ActionAdjustAccountRating, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "user_id": strconv.FormatInt(req.UserID, 10),
                        "amount":  strconv.FormatInt(req.Amount, 10),
                }
                previous, err := s.rating.Rating(ctx, req.UserID)
                switch {
                case err == nil:
                        details["previous_found"] = true
                        details["previous_level"] = previous.Level
                        details["previous_stars"] = strconv.FormatInt(previous.Stars, 10)
                        details["previous_manual_component"] = strconv.FormatInt(previous.ManualComponent, 10)
                case errors.Is(err, domain.ErrAccountRatingNotFound):
                        details["previous_found"] = false
                default:
                        return CommandResult{Details: details}, accountRatingError(err)
                }
                if req.DryRun {
                        return CommandResult{Message: "account rating adjustment validated", Details: details}, nil
                }
                rating, applied, err := s.rating.Adjust(ctx, domain.AdjustAccountRatingRequest{
                        UserID:     req.UserID,
                        Amount:     req.Amount,
                        Reason:     req.Reason,
                        Actor:      req.Actor,
                        CommandKey: "admin-rating-adjust:" + req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, accountRatingError(err)
                }
                details["applied"] = applied
                mergeAccountRatingDetails(details, rating)
                message := "account rating adjusted"
                if !applied {
                        message = "account rating adjustment replayed"
                }
                return CommandResult{Message: message, Details: details}, nil
        })
}

// collectibleOwnerPeer resolves the optional owner of a collectible asset. At
// most one identifier may be set; neither yields the zero peer, which the
// lifecycle reads as "the operator vault".
func collectibleOwnerPeer(userID, channelID int64) (domain.Peer, error) {
        if userID < 0 || channelID < 0 {
                return domain.Peer{}, fmt.Errorf("owner id must be positive")
        }
        if userID > 0 && channelID > 0 {
                return domain.Peer{}, fmt.Errorf("at most one of user id or channel id is allowed")
        }
        switch {
        case userID > 0:
                return domain.Peer{Type: domain.PeerTypeUser, ID: userID}, nil
        case channelID > 0:
                return domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, nil
        default:
                return domain.Peer{}, nil
        }
}

// collectiblePurchaseDate resolves the optional Unix purchase timestamp. Zero
// means "now", so a mint always records a complete, reproducible provenance
// entry; the int32 bound matches the TL date field clients render.
func collectiblePurchaseDate(unix int64, now func() time.Time) (time.Time, error) {
        if unix == 0 {
                return now().UTC(), nil
        }
        if unix < 0 || unix > math.MaxInt32 {
                return time.Time{}, fmt.Errorf("purchase_date must be a non-negative int32 Unix timestamp")
        }
        return time.Unix(unix, 0).UTC(), nil
}

// mergeAccountRatingDetails records the computed projection in command details.
// Every score component crosses the JSON boundary as a decimal string so an
// audit entry reproduces the exact int64 the store holds.
func mergeAccountRatingDetails(details map[string]any, rating domain.AccountRating) {
        details["level"] = rating.Level
        details["stars"] = strconv.FormatInt(rating.Stars, 10)
        details["current_level_stars"] = strconv.FormatInt(rating.CurrentLevelStars, 10)
        details["has_next_level"] = rating.HasNextLevel
        if rating.HasNextLevel {
                details["next_level_stars"] = strconv.FormatInt(rating.NextLevelStars, 10)
        }
        details["stars_component"] = strconv.FormatInt(rating.StarsComponent, 10)
        details["activity_component"] = strconv.FormatInt(rating.ActivityComponent, 10)
        details["penalty_component"] = strconv.FormatInt(rating.PenaltyComponent, 10)
        details["manual_component"] = strconv.FormatInt(rating.ManualComponent, 10)
        details["pending_stars"] = strconv.FormatInt(rating.PendingStars, 10)
        if !rating.PendingDate.IsZero() {
                details["pending_date"] = rating.PendingDate.UTC().Format(time.RFC3339)
        }
        details["version"] = strconv.FormatInt(rating.Version, 10)
}

// CollectibleUsernameErrorCode maps a collectible-username domain error onto the
// stable code the admin panel switches on. An unmapped error returns "" so the
// caller can fall back to a generic failure instead of inventing a code.
func CollectibleUsernameErrorCode(err error) string {
        switch {
        case err == nil:
                return ""
        case errors.Is(err, domain.ErrUsernameOccupied):
                return CodeUsernameOccupied
        case errors.Is(err, domain.ErrCollectibleUsernameNotFound), errors.Is(err, domain.ErrUsernameNotOccupied):
                return CodeCollectibleNotFound
        case errors.Is(err, domain.ErrCollectibleUsernameBurned):
                return CodeCollectibleBurned
        case errors.Is(err, domain.ErrCollectibleUsernameLimit):
                return CodeCollectiblePeerLimit
        case errors.Is(err, domain.ErrCollectibleUsernameNotOwned):
                return CodeCollectibleNotOwned
        case errors.Is(err, domain.ErrCollectibleCurrencyInvalid):
                return CodeCollectibleCurrencyInvalid
        case errors.Is(err, domain.ErrUsernameNotCollectible), errors.Is(err, domain.ErrUsernameNotEditable):
                return CodeUsernameNotCollectible
        case errors.Is(err, domain.ErrUsernameInvalid):
                return CodeUsernameInvalid
        case errors.Is(err, domain.ErrCollectibleUsernameStateInvalid), errors.Is(err, domain.ErrUsernameOrderInvalid):
                return CodeCollectibleStateInvalid
        default:
                return ""
        }
}

// AccountRatingErrorCode maps an account-rating domain error onto its stable
// admin code. An unmapped error returns "".
func AccountRatingErrorCode(err error) string {
        switch {
        case err == nil:
                return ""
        case errors.Is(err, domain.ErrAccountRatingNotFound):
                return CodeRatingNotFound
        case errors.Is(err, domain.ErrAccountRatingAdjustmentInvalid):
                return CodeRatingAdjustmentInvalid
        case errors.Is(err, domain.ErrAccountRatingWeightsInvalid):
                return CodeRatingWeightsInvalid
        default:
                return ""
        }
}

// collectibleUsernameError / accountRatingError prefix a recognised domain error
// with its stable code, so the journalled command result and the operator both
// see "CODE: message" instead of a bare Go string. Unrecognised errors are
// returned untouched: inventing a code for an unknown failure would be worse
// than reporting it verbatim.
func collectibleUsernameError(err error) error {
        if code := CollectibleUsernameErrorCode(err); code != "" {
                return codedError(code, err)
        }
        return err
}

func accountRatingError(err error) error {
        if code := AccountRatingErrorCode(err); code != "" {
                return codedError(code, err)
        }
        return err
}

func codedError(code string, err error) error {
        if err == nil {
                return nil
        }
        return fmt.Errorf("%s: %w", code, err)
}

func (s *Service) SetChannelVerified(ctx context.Context, req SetChannelVerifiedRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelVerified, 0, target, req, func() (CommandResult, error) {
                ch, err := s.channels.GetChannelByID(ctx, req.ChannelID)
                if err != nil {
                        return CommandResult{}, err
                }
                if ch.Monoforum || (!ch.Broadcast && !ch.Megagroup) {
                        return CommandResult{}, domain.ErrChannelInvalid
                }
                details := map[string]any{
                        "title":             ch.Title,
                        "username":          ch.Username,
                        "broadcast":         ch.Broadcast,
                        "megagroup":         ch.Megagroup,
                        "previous_verified": ch.Verified,
                        "new_verified":      req.Verified,
                        "would_change":      ch.Verified != req.Verified,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.SetVerified(ctx, req.ChannelID, req.Verified)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_verified"] = updated.Verified
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel verified updated", Details: details}, nil
        })
}

// SetChannelFlags sets or clears the scam/fake moderation flags on a channel or
// supergroup. Both flags are applied together from the desired state.
func (s *Service) SetChannelFlags(ctx context.Context, req SetChannelFlagsRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        if req.Scam && req.Fake {
                return CommandResult{}, domain.ErrPeerModerationFlagsInvalid
        }
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelFlags, 0, target, req, func() (CommandResult, error) {
                ch, err := s.channels.GetChannelByID(ctx, req.ChannelID)
                if err != nil {
                        return CommandResult{}, err
                }
                if ch.Monoforum || (!ch.Broadcast && !ch.Megagroup) {
                        return CommandResult{}, domain.ErrChannelInvalid
                }
                details := map[string]any{
                        "title": ch.Title, "username": ch.Username,
                        "previous_scam": ch.Scam, "previous_fake": ch.Fake,
                        "new_scam": req.Scam, "new_fake": req.Fake,
                        "would_change": ch.Scam != req.Scam || ch.Fake != req.Fake,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.SetScamFake(ctx, req.ChannelID, req.Scam, req.Fake)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_scam"] = updated.Scam
                details["updated_fake"] = updated.Fake
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel flags updated", Details: details}, nil
        })
}

// ActionCreatePrepaidGiveaway — аудит-действие создания предоплаченного розыгрыша.
const ActionCreatePrepaidGiveaway = "channel.prepaid_giveaway.create"

// CreatePrepaidGiveawayRequest — параметры предоплаченного розыгрыша канала
// (раунд 60): подписочный (months+quantity) или звёздный (stars+quantity+boosts).
type CreatePrepaidGiveawayRequest struct {
        CommandMeta
        ChannelID int64  `json:"channel_id"`
        Kind      string `json:"kind"`
        Months    int    `json:"months"`
        Stars     int64  `json:"stars"`
        Quantity  int    `json:"quantity"`
        Boosts    int    `json:"boosts"`
        ActorID   int64  `json:"actor_id"`
}

// CreateChannelPrepaidGiveaway создаёт предоплаченный розыгрыш для канала.
// Звёздные записи требуют делимости звёзд на число победителей:
// stars_giveaways хранит целое per_user_stars (users*per_user = stars).
func (s *Service) CreateChannelPrepaidGiveaway(ctx context.Context, req CreatePrepaidGiveawayRequest) (domain.ChannelPrepaidGiveaway, error) {
        if req.ChannelID <= 0 || req.Quantity <= 0 {
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("channel_id and quantity are required")
        }
        store, ok := s.channels.(PrepaidGiveawayService)
        if !ok {
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("prepaid giveaways are not configured")
        }
        kind := domain.PrepaidGiveawayKind(strings.ToLower(strings.TrimSpace(req.Kind)))
        if kind != domain.PrepaidGiveawayPremium && kind != domain.PrepaidGiveawayStars {
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("kind must be premium or stars")
        }
        giveaway := domain.ChannelPrepaidGiveaway{
                ChannelID: req.ChannelID, Kind: kind, Months: req.Months, Stars: req.Stars,
                Quantity: req.Quantity, Boosts: req.Boosts, CreatedBy: req.ActorID,
        }
        if !giveaway.Valid() {
                if kind == domain.PrepaidGiveawayPremium {
                        return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("months must be positive for premium giveaways")
                }
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("stars must be positive for stars giveaways")
        }
        if kind == domain.PrepaidGiveawayStars && req.Stars%int64(req.Quantity) != 0 {
                return domain.ChannelPrepaidGiveaway{}, fmt.Errorf("stars must be divisible by quantity (per-user stars must be whole)")
        }
        return store.CreatePrepaidGiveaway(ctx, giveaway)
}

// ListChannelPrepaidGiveaways — список предоплаченных розыгрышей канала.
func (s *Service) ListChannelPrepaidGiveaways(ctx context.Context, channelID int64) ([]domain.ChannelPrepaidGiveaway, error) {
        if channelID <= 0 {
                return nil, fmt.Errorf("channel_id is required")
        }
        store, ok := s.channels.(PrepaidGiveawayService)
        if !ok {
                return nil, fmt.Errorf("prepaid giveaways are not configured")
        }
        return store.ListPrepaidGiveaways(ctx, channelID, "", 200)
}

// SetChannelSettings applies an admin moderation-settings patch to a channel/supergroup.
func (s *Service) SetChannelSettings(ctx context.Context, req SetChannelSettingsRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        if req.SlowmodeSeconds != nil && (*req.SlowmodeSeconds < 0 || *req.SlowmodeSeconds > 86400) {
                return CommandResult{}, fmt.Errorf("slowmode_seconds must be between 0 and 86400")
        }
        patch := domain.ChannelAdminSettings{
                Gigagroup: req.Gigagroup, AntiSpam: req.AntiSpam, ParticipantsHidden: req.ParticipantsHidden,
                NoForwards: req.NoForwards, JoinToSend: req.JoinToSend, JoinRequest: req.JoinRequest, SlowmodeSeconds: req.SlowmodeSeconds,
        }
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelSettings, 0, target, req, func() (CommandResult, error) {
                if patch.Empty() {
                        return CommandResult{}, fmt.Errorf("no settings provided")
                }
                details := boolIntPatchDetails(patch)
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.AdminSetSettings(ctx, req.ChannelID, patch)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated"] = true
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel settings updated", Details: details}, nil
        })
}

func (s *Service) SetChannelAvatar(ctx context.Context, req SetChannelAvatarRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil || s.photos == nil {
                return CommandResult{}, fmt.Errorf("admin channel avatar dependencies are not configured")
        }
        if len(req.Data) == 0 || len(req.Data) > MaxAccountAvatarBytes || !s.photos.ValidateAvatarUpload(req.Data) {
                return CommandResult{}, domain.ErrPhotoInvalid
        }
        digest := sha256.Sum256(req.Data)
        req.ContentSHA256 = hex.EncodeToString(digest[:])
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelAvatar, 0, target, req, func() (CommandResult, error) {
                channel, err := s.channels.GetChannelByID(ctx, req.ChannelID)
                if err != nil {
                        return CommandResult{}, err
                }
                if channel.Deleted || channel.Monoforum || (!channel.Broadcast && !channel.Megagroup) {
                        return CommandResult{}, domain.ErrChannelInvalid
                }
                details := map[string]any{
                        "file_name":         req.FileName,
                        "bytes":             len(req.Data),
                        "content_sha256":    req.ContentSHA256,
                        "previous_photo_id": strconv.FormatInt(channel.PhotoID, 10),
                }
                if req.DryRun {
                        return CommandResult{Message: "channel avatar update validated", Details: details}, nil
                }
                photo, err := s.photos.CreateAvatarFromBytes(ctx, req.Data)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                updated, err := s.channels.AdminSetPhoto(ctx, req.ChannelID, photo)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["photo_id"] = strconv.FormatInt(photo.ID, 10)
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel avatar updated", Details: details}, nil
        })
}

// SetChannelUsername force-sets or clears a channel username.
func (s *Service) SetChannelUsername(ctx context.Context, req SetChannelUsernameRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        username := strings.TrimSpace(strings.TrimPrefix(req.Username, "@"))
        req.Username = username
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelUsername, 0, target, req, func() (CommandResult, error) {
                details := map[string]any{"new_username": username}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.AdminSetUsername(ctx, req.ChannelID, username)
                if err != nil {
                        return CommandResult{}, err
                }
                details["updated_username"] = updated.Username
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel username updated", Details: details}, nil
        })
}

// SetChannelColor force-sets or clears a channel name/profile color.
func (s *Service) SetChannelColor(ctx context.Context, req SetChannelColorRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        color := domain.ChannelPeerColor{HasColor: req.HasColor, Color: req.Color, BackgroundEmojiID: req.BackgroundEmojiID}
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelColor, 0, target, req, func() (CommandResult, error) {
                details := map[string]any{"for_profile": req.ForProfile, "has_color": req.HasColor, "color": req.Color}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.AdminSetColor(ctx, req.ChannelID, req.ForProfile, color)
                if err != nil {
                        return CommandResult{}, err
                }
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel color updated", Details: details}, nil
        })
}

// SetChannelEmojiStatus force-sets or clears (document_id=0) a channel emoji status.
func (s *Service) SetChannelEmojiStatus(ctx context.Context, req SetChannelEmojiStatusRequest) (CommandResult, error) {
        if req.ChannelID <= 0 {
                return CommandResult{}, fmt.Errorf("channel_id is required")
        }
        if s == nil || s.channels == nil {
                return CommandResult{}, fmt.Errorf("admin channel dependency is not configured")
        }
        status := domain.ChannelEmojiStatus{DocumentID: req.DocumentID, Until: req.Until}
        target := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
        return s.runCommand(ctx, req.CommandMeta, ActionSetChannelEmojiStatus, 0, target, req, func() (CommandResult, error) {
                details := map[string]any{"document_id": strconv.FormatInt(req.DocumentID, 10), "until": req.Until}
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                updated, err := s.channels.AdminSetEmojiStatus(ctx, req.ChannelID, status)
                if err != nil {
                        return CommandResult{}, err
                }
                if err := s.notifyChannelChanged(ctx, updated); err != nil {
                        details["notify_error"] = err.Error()
                }
                return CommandResult{Message: "channel emoji status updated", Details: details}, nil
        })
}

func boolIntPatchDetails(p domain.ChannelAdminSettings) map[string]any {
        details := map[string]any{}
        if p.Gigagroup != nil {
                details["gigagroup"] = *p.Gigagroup
        }
        if p.AntiSpam != nil {
                details["antispam"] = *p.AntiSpam
        }
        if p.ParticipantsHidden != nil {
                details["participants_hidden"] = *p.ParticipantsHidden
        }
        if p.NoForwards != nil {
                details["noforwards"] = *p.NoForwards
        }
        if p.JoinToSend != nil {
                details["join_to_send"] = *p.JoinToSend
        }
        if p.JoinRequest != nil {
                details["join_request"] = *p.JoinRequest
        }
        if p.SlowmodeSeconds != nil {
                details["slowmode_seconds"] = *p.SlowmodeSeconds
        }
        return details
}

func (s *Service) RevokeSessions(ctx context.Context, req RevokeSessionsRequest) (CommandResult, error) {
        if req.UserID <= 0 {
                return CommandResult{}, fmt.Errorf("user_id is required")
        }
        if s == nil || s.auth == nil || s.revoker == nil {
                return CommandResult{}, fmt.Errorf("admin auth dependencies are not configured")
        }
        if (req.Hash == 0 && req.KeepHash == 0 && !req.RevokeAll) || (req.Hash != 0 && (req.KeepHash != 0 || req.RevokeAll)) {
                return CommandResult{}, fmt.Errorf("choose one revoke mode")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRevokeSessions, req.UserID, domain.Peer{}, req, func() (CommandResult, error) {
                items, err := s.auth.ListAuthorizations(ctx, req.UserID)
                if err != nil {
                        return CommandResult{}, err
                }
                targets, keep, err := revokeTargets(items, req)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{
                        "target_hashes": authorizationHashes(targets),
                        "target_count":  len(targets),
                        "keep_hash":     keep.Hash,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                var revoked []domain.Authorization
                if req.Hash != 0 {
                        deleted, found, err := s.auth.ResetAuthorization(ctx, req.UserID, req.Hash)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        if found {
                                revoked = append(revoked, deleted)
                        }
                } else {
                        deleted, err := s.auth.ResetAuthorizations(ctx, req.UserID, keep.AuthKeyID)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        revoked = append(revoked, deleted...)
                }
                for _, a := range revoked {
                        if err := s.revoker.RevokeAuthorizationAuthKey(ctx, a.AuthKeyID, req.UserID); err != nil {
                                return CommandResult{}, err
                        }
                }
                details["revoked_hashes"] = authorizationHashes(revoked)
                details["revoked_count"] = len(revoked)
                return CommandResult{Message: "sessions revoked", Details: details}, nil
        })
}

func (s *Service) DeletePrivateMessages(ctx context.Context, req DeletePrivateMessagesRequest) (CommandResult, error) {
        ids, err := normalizeIDs(req.IDs)
        if err != nil {
                return CommandResult{}, err
        }
        req.IDs = ids
        if req.OwnerUserID <= 0 || req.Peer.Type != domain.PeerTypeUser || req.Peer.ID <= 0 {
                return CommandResult{}, fmt.Errorf("owner_user_id and user peer are required")
        }
        if s == nil || s.messages == nil {
                return CommandResult{}, fmt.Errorf("admin message dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeletePrivateMessages, req.OwnerUserID, req.Peer, req, func() (CommandResult, error) {
                list, err := s.messages.GetMessages(ctx, req.OwnerUserID, req.IDs)
                if err != nil {
                        return CommandResult{}, err
                }
                found, missing, err := validatePrivateMessageSelection(req.OwnerUserID, req.Peer, req.IDs, list.Messages)
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{
                        "requested_ids": req.IDs,
                        "found_ids":     found,
                        "missing_ids":   missing,
                        "revoke":        req.Revoke,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                if len(missing) > 0 {
                        return CommandResult{}, fmt.Errorf("messages not found for owner/peer: %v", missing)
                }
                res, err := s.messages.DeleteMessages(ctx, req.OwnerUserID, domain.DeleteMessagesRequest{
                        OwnerUserID: req.OwnerUserID,
                        IDs:         req.IDs,
                        Revoke:      req.Revoke,
                        Date:        int(s.now().Unix()),
                })
                if err != nil {
                        return CommandResult{}, err
                }
                details["deleted"] = summarizeDeleteResult(res)
                details["changed"] = res.Changed()
                return CommandResult{Message: "messages deleted", Details: details}, nil
        })
}

func (s *Service) DeletePrivateHistory(ctx context.Context, req DeletePrivateHistoryRequest) (CommandResult, error) {
        if req.OwnerUserID <= 0 || req.Peer.Type != domain.PeerTypeUser || req.Peer.ID <= 0 {
                return CommandResult{}, fmt.Errorf("owner_user_id and user peer are required")
        }
        if req.MaxID < 0 || req.MaxID > domain.MaxMessageBoxID || req.MinDate < 0 || req.MaxDate < 0 {
                return CommandResult{}, domain.ErrMessageIDInvalid
        }
        if req.MaxBatches <= 0 {
                req.MaxBatches = 10
        }
        if req.MaxBatches > maxHistoryBatches {
                return CommandResult{}, fmt.Errorf("max_batches exceeds %d", maxHistoryBatches)
        }
        if s == nil || s.messages == nil {
                return CommandResult{}, fmt.Errorf("admin message dependency is not configured")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeletePrivateHistory, req.OwnerUserID, req.Peer, req, func() (CommandResult, error) {
                preview, err := s.messages.GetHistory(ctx, req.OwnerUserID, domain.MessageFilter{
                        HasPeer: true,
                        Peer:    req.Peer,
                        MaxID:   req.MaxID,
                        Limit:   50,
                })
                if err != nil {
                        return CommandResult{}, err
                }
                details := map[string]any{
                        "preview_ids":       messageIDs(preview.Messages),
                        "preview_count":     len(preview.Messages),
                        "batch_limit":       domain.MaxDeleteHistoryBatch,
                        "max_batches":       req.MaxBatches,
                        "revoke":            req.Revoke,
                        "just_clear":        req.JustClear,
                        "date_range_filter": req.MinDate != 0 || req.MaxDate != 0,
                }
                if req.DryRun {
                        return CommandResult{Message: "dry-run completed", Details: details}, nil
                }
                totalDeleted := 0
                ownerBatches := make([]any, 0, req.MaxBatches)
                offset := 0
                for batch := 0; batch < req.MaxBatches; batch++ {
                        res, err := s.messages.DeleteHistory(ctx, req.OwnerUserID, domain.DeleteHistoryRequest{
                                OwnerUserID: req.OwnerUserID,
                                Peer:        req.Peer,
                                MaxID:       req.MaxID,
                                MinDate:     req.MinDate,
                                MaxDate:     req.MaxDate,
                                JustClear:   req.JustClear,
                                Revoke:      req.Revoke,
                                Date:        int(s.now().Unix()),
                        })
                        if err != nil {
                                return CommandResult{}, err
                        }
                        self := res.Self()
                        totalDeleted += len(self.MessageIDs)
                        ownerBatches = append(ownerBatches, summarizeDeleteResult(res)...)
                        offset = res.Offset
                        if res.Offset == 0 {
                                break
                        }
                }
                details["deleted_count"] = totalDeleted
                details["deleted"] = ownerBatches
                details["has_more"] = offset != 0
                msg := "history deleted"
                if offset != 0 {
                        msg = "history partially deleted; run another command to continue"
                }
                return CommandResult{Message: msg, Details: details}, nil
        })
}

// applyStarGiftIssueSettings переносит административные настройки выпуска
// («кем выпущено», количество, лимит-на-пользователя, birthday, премиум, дата
// разблокировки покупки) в catalog write. nil-настройка не трогает write:
// для загрузки своего подарка это эквивалентно нулю (поля write по умолчанию
// пустые), для импорта из снимка сохраняет значения снимка. Валидация
// зеркалит SQL-констрейнты star_gift_catalog_revision_supply_check /
// released_by_check: limited и limited_per_user выводятся из положительности
// соответствующих счётчиков.
func applyStarGiftIssueSettings(write *domain.StarGiftCatalogWrite, total, remains, perUserTotal, lockedUntil *int,
        releasedType string, releasedID int64, birthday, requirePremium *bool) error {
        if total != nil && *total < 0 || remains != nil && *remains < 0 ||
                perUserTotal != nil && *perUserTotal < 0 || lockedUntil != nil && *lockedUntil < 0 ||
                total == nil && remains != nil && *remains > 0 {
                return domain.ErrStarGiftInvalid
        }
        if total != nil && remains != nil && *remains > *total {
                return domain.ErrStarGiftInvalid
        }
        if total != nil {
                if *total > 0 {
                        write.Limited = true
                }
                write.AvailabilityTotal = *total
                if remains != nil {
                        write.AvailabilityRemains = *remains
                } else {
                        write.AvailabilityRemains = *total
                }
        } else if remains != nil {
                write.AvailabilityRemains = *remains
        }
        if perUserTotal != nil {
                write.LimitedPerUser = *perUserTotal > 0
                write.PerUserTotal = *perUserTotal
        }
        if birthday != nil {
                write.Birthday = *birthday
        }
        if requirePremium != nil {
                write.RequirePremium = *requirePremium
        }
        if lockedUntil != nil {
                write.LockedUntilDate = *lockedUntil
        }
        if strings.TrimSpace(releasedType) != "" || releasedID != 0 {
                peerType := domain.PeerType(strings.ToLower(strings.TrimSpace(releasedType)))
                if releasedID <= 0 || (peerType != domain.PeerTypeUser && peerType != domain.PeerTypeChannel) {
                        return domain.ErrStarGiftInvalid
                }
                write.ReleasedBy = domain.Peer{Type: peerType, ID: releasedID}
        }
        return nil
}

// applyStarGiftAuctionSettings переносит настройки аукциона запроса в catalog
// write (раунд 32). nil-настройка сохраняет текущее значение write (для импорта
// из снимка — значения снимка); auction=false обнуляет все аукционные поля
// (зеркало второй ветки констрейнта star_gift_catalog_revision_auction_check),
// auction=true требует slug, положительные подарки-на-раунд и дату старта.
func applyStarGiftAuctionSettings(write *domain.StarGiftCatalogWrite, auction *bool, slug string, perRound, startDate *int) error {
        if perRound != nil && *perRound < 0 || startDate != nil && *startDate < 0 {
                return domain.ErrStarGiftInvalid
        }
        enabled := write.Auction
        if auction != nil {
                enabled = *auction
        }
        if !enabled {
                write.Auction = false
                write.AuctionSlug = ""
                write.GiftsPerRound = 0
                write.AuctionStartDate = 0
                return nil
        }
        write.Auction = true
        if trimmed := strings.ToLower(strings.TrimSpace(slug)); trimmed != "" {
                write.AuctionSlug = trimmed
        }
        if perRound != nil {
                write.GiftsPerRound = *perRound
        }
        if startDate != nil {
                write.AuctionStartDate = *startDate
        }
        if strings.TrimSpace(write.AuctionSlug) == "" || write.GiftsPerRound <= 0 || write.AuctionStartDate <= 0 {
                return domain.ErrStarGiftInvalid
        }
        return nil
}

// starGiftAuctionDetails — поля аукциона для audit-деталей команды.
func starGiftAuctionDetails(write *domain.StarGiftCatalogWrite) map[string]any {
        return map[string]any{
                "auction": write.Auction, "auction_slug": write.AuctionSlug,
                "gifts_per_round": write.GiftsPerRound, "auction_start_date": write.AuctionStartDate,
        }
}

// applyStarGiftIssueSettingsWrite — зеркало applyStarGiftIssueSettings для
// StarGiftCatalogSettingsWrite (команда gifts.update_settings, раунд 32).
func applyStarGiftIssueSettingsWrite(write *domain.StarGiftCatalogSettingsWrite, total, remains, perUserTotal, lockedUntil *int,
        releasedType string, releasedID int64, birthday, requirePremium *bool) error {
        if total != nil && *total < 0 || remains != nil && *remains < 0 ||
                perUserTotal != nil && *perUserTotal < 0 || lockedUntil != nil && *lockedUntil < 0 ||
                total == nil && remains != nil && *remains > 0 {
                return domain.ErrStarGiftInvalid
        }
        if total != nil && remains != nil && *remains > *total {
                return domain.ErrStarGiftInvalid
        }
        if total != nil {
                if *total > 0 {
                        write.Limited = true
                }
                write.AvailabilityTotal = *total
                if remains != nil {
                        write.AvailabilityRemains = *remains
                } else {
                        write.AvailabilityRemains = *total
                }
        } else if remains != nil {
                write.AvailabilityRemains = *remains
        }
        if perUserTotal != nil {
                write.LimitedPerUser = *perUserTotal > 0
                write.PerUserTotal = *perUserTotal
        }
        if birthday != nil {
                write.Birthday = *birthday
        }
        if requirePremium != nil {
                write.RequirePremium = *requirePremium
        }
        if lockedUntil != nil {
                write.LockedUntilDate = *lockedUntil
        }
        if strings.TrimSpace(releasedType) != "" || releasedID != 0 {
                peerType := domain.PeerType(strings.ToLower(strings.TrimSpace(releasedType)))
                if releasedID <= 0 || (peerType != domain.PeerTypeUser && peerType != domain.PeerTypeChannel) {
                        return domain.ErrStarGiftInvalid
                }
                write.ReleasedBy = domain.Peer{Type: peerType, ID: releasedID}
        }
        return nil
}

// applyStarGiftAuctionWrite — зеркало applyStarGiftAuctionSettings для
// StarGiftCatalogSettingsWrite (команда gifts.update_settings, раунд 32).
func applyStarGiftAuctionWrite(write *domain.StarGiftCatalogSettingsWrite, auction *bool, slug string, perRound, startDate *int) error {
        if perRound != nil && *perRound < 0 || startDate != nil && *startDate < 0 {
                return domain.ErrStarGiftInvalid
        }
        enabled := write.Auction
        if auction != nil {
                enabled = *auction
        }
        if !enabled {
                write.Auction = false
                write.AuctionSlug = ""
                write.GiftsPerRound = 0
                write.AuctionStartDate = 0
                return nil
        }
        write.Auction = true
        if trimmed := strings.ToLower(strings.TrimSpace(slug)); trimmed != "" {
                write.AuctionSlug = trimmed
        }
        if perRound != nil {
                write.GiftsPerRound = *perRound
        }
        if startDate != nil {
                write.AuctionStartDate = *startDate
        }
        if strings.TrimSpace(write.AuctionSlug) == "" || write.GiftsPerRound <= 0 || write.AuctionStartDate <= 0 {
                return domain.ErrStarGiftInvalid
        }
        return nil
}

// starGiftIssueSettingsDetails — поля настроек выпуска write для audit-деталей.
func starGiftIssueSettingsDetails(write *domain.StarGiftCatalogSettingsWrite) map[string]any {
        details := map[string]any{
                "availability_total": write.AvailabilityTotal, "availability_remains": write.AvailabilityRemains,
                "per_user_total": write.PerUserTotal, "birthday": write.Birthday,
                "require_premium": write.RequirePremium, "locked_until_date": write.LockedUntilDate,
        }
        if write.ReleasedBy.ID > 0 {
                details["released_by"] = string(write.ReleasedBy.Type) + ":" + strconv.FormatInt(write.ReleasedBy.ID, 10)
        }
        return details
}

// starGiftAuctionWriteDetails — поля аукциона write для audit-деталей.
func starGiftAuctionWriteDetails(write *domain.StarGiftCatalogSettingsWrite) map[string]any {
        return map[string]any{
                "auction": write.Auction, "auction_slug": write.AuctionSlug,
                "gifts_per_round": write.GiftsPerRound, "auction_start_date": write.AuctionStartDate,
        }
}

// starGiftWhitelistWrite конвертирует настройки вайтлиста запроса в доменную
// запись для апсерта в транзакции ревизии.
func starGiftWhitelistWrite(settings *StarGiftWhitelistSettings) *domain.GiftWhitelistWrite {
        if settings == nil {
                return nil
        }
        // allowed_buyers нормализуются сразу (trim/пустые/дубликаты), чтобы write
        // нёс канонический список и в unit-тестах, и в audit-детали; апсерт в
        // postgres-адаптере выполняет ту же нормализацию повторно (идемпотентно).
        return &domain.GiftWhitelistWrite{
                AllowedBuyers:    normalizeStarGiftBuyerList(settings.AllowedBuyers),
                Hidden:           settings.Hidden,
                Numbered:         settings.Numbered,
                DisallowUpgrades: settings.DisallowUpgrades,
                DisallowResell:   settings.DisallowResell,
                Apply:            settings.Apply,
        }
}

// normalizeStarGiftBuyerList — общая канонизация allowed_buyers: строки
// обрезаются, пустые и дубликаты отбрасываются, порядок — первый вход.
func normalizeStarGiftBuyerList(values []string) []string {
        out := make([]string, 0, len(values))
        seen := make(map[string]struct{}, len(values))
        for _, value := range values {
                value = strings.TrimSpace(value)
                if value == "" {
                        continue
                }
                if _, duplicate := seen[value]; duplicate {
                        continue
                }
                seen[value] = struct{}{}
                out = append(out, value)
        }
        return out
}

// starGiftIssueDetails — поля настроек выпуска для audit-деталей команды.
func starGiftIssueDetails(write *domain.StarGiftCatalogWrite) map[string]any {
        details := map[string]any{
                "availability_total": write.AvailabilityTotal, "availability_remains": write.AvailabilityRemains,
                "per_user_total": write.PerUserTotal, "birthday": write.Birthday,
                "require_premium": write.RequirePremium, "locked_until_date": write.LockedUntilDate,
        }
        if write.ReleasedBy.ID > 0 {
                details["released_by"] = string(write.ReleasedBy.Type) + ":" + strconv.FormatInt(write.ReleasedBy.ID, 10)
        }
        return details
}

func (s *Service) ImportStarGift(ctx context.Context, req ImportStarGiftRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil {
                return CommandResult{}, fmt.Errorf("star gift service is not configured")
        }
        if req.GiftID < 0 || req.Stars <= 0 || req.ConvertStars < 0 || req.ConvertStars > req.Stars ||
                req.SortOrder < math.MinInt32 || req.SortOrder > math.MaxInt32 ||
                len([]rune(strings.TrimSpace(req.Title))) > domain.MaxStarGiftTitleRunes {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        animation, err := s.gifts.PrepareAnimation(req.FileName, req.Data)
        if err != nil {
                return CommandResult{}, err
        }
        req.ContentSHA = hex.EncodeToString(animation.SHA256)
        write := domain.StarGiftCatalogWrite{
                GiftID: req.GiftID, Title: req.Title, Stars: req.Stars, ConvertStars: req.ConvertStars,
                Enabled: req.Enabled, SortOrder: req.SortOrder, Animation: animation,
                Actor: req.Actor, CommandID: req.CommandID,
        }
        // Раунд 31: настройки выпуска и вайтлиста из админки.
        if err := applyStarGiftIssueSettings(&write, req.AvailabilityTotal, req.AvailabilityRemains,
                req.PerUserTotal, req.LockedUntilDate, req.ReleasedByType, req.ReleasedByID,
                req.Birthday, req.RequirePremium); err != nil {
                return CommandResult{}, err
        }
        // Раунд 32: настройки аукциона (включение, slug, подарки-на-раунд, старт).
        if err := applyStarGiftAuctionSettings(&write, req.Auction, req.AuctionSlug, req.GiftsPerRound, req.AuctionStartDate); err != nil {
                return CommandResult{}, err
        }
        write.Whitelist = starGiftWhitelistWrite(req.Whitelist)
        return s.runCommand(ctx, req.CommandMeta, ActionImportStarGift, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "gift_id": strconv.FormatInt(req.GiftID, 10), "title": strings.TrimSpace(req.Title),
                        "stars": strconv.FormatInt(req.Stars, 10), "convert_stars": strconv.FormatInt(req.ConvertStars, 10),
                        "enabled": req.Enabled, "sort_order": req.SortOrder,
                        "source_format": animation.SourceFormat, "source_name": animation.SourceName,
                        "sha256": req.ContentSHA, "width": animation.Width, "height": animation.Height,
                        "frame_rate": animation.FrameRate, "compressed_bytes": len(animation.TGS), "json_bytes": len(animation.JSON),
                }
                for key, value := range starGiftIssueDetails(&write) {
                        details[key] = value
                }
                for key, value := range starGiftAuctionDetails(&write) {
                        details[key] = value
                }
                if write.Whitelist != nil {
                        details["whitelist"] = map[string]any{
                                "apply": write.Whitelist.Apply, "allowed_buyers": len(write.Whitelist.AllowedBuyers),
                                "hidden": write.Whitelist.Hidden, "numbered": write.Whitelist.Numbered,
                                "disallow_upgrades": write.Whitelist.DisallowUpgrades, "disallow_resell": write.Whitelist.DisallowResell,
                        }
                }
                if req.DryRun {
                        return CommandResult{Message: "star gift import validated", Details: details}, nil
                }
                entry, err := s.gifts.CreateCatalogRevision(ctx, write)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["gift_id"] = strconv.FormatInt(entry.Gift.ID, 10)
                details["revision_id"] = strconv.FormatInt(entry.Gift.RevisionID, 10)
                details["revision"] = entry.Revision
                return CommandResult{Message: "star gift imported", Details: details}, nil
        })
}

func (s *Service) OfficialStarGifts(ctx context.Context) ([]officialgifts.GiftSummary, error) {
        if s == nil || s.officialGifts == nil {
                return nil, officialgifts.ErrUnavailable
        }
        return s.officialGifts.List(ctx)
}

func (s *Service) OfficialStarGiftAnimation(ctx context.Context, sourceGiftID string) ([]byte, bool, error) {
        if s == nil || s.officialGifts == nil || s.gifts == nil {
                return nil, false, officialgifts.ErrUnavailable
        }
        id, err := strconv.ParseInt(strings.TrimSpace(sourceGiftID), 10, 64)
        if err != nil || id <= 0 {
                return nil, false, officialgifts.ErrNotFound
        }
        bundle, err := s.officialGifts.Bundle(ctx, id, false)
        if errors.Is(err, officialgifts.ErrNotFound) {
                return nil, false, nil
        }
        if err != nil {
                return nil, false, err
        }
        animation, err := s.gifts.PrepareOfficialAnimation(bundle.BaseDocument.FileName, bundle.BaseDocument.Data)
        if err != nil {
                return nil, false, err
        }
        return animation.JSON, true, nil
}

func (s *Service) ImportOfficialStarGift(ctx context.Context, req ImportOfficialStarGiftRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil || s.officialGifts == nil {
                return CommandResult{}, fmt.Errorf("official star gift importer is not configured")
        }
        sourceID, err := strconv.ParseInt(strings.TrimSpace(req.SourceGiftID), 10, 64)
        if err != nil || sourceID <= 0 || req.GiftID < 0 || req.SortOrder < math.MinInt32 || req.SortOrder > math.MaxInt32 {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        bundle, err := s.officialGifts.Bundle(ctx, sourceID, req.IncludeCollectible)
        if err != nil {
                return CommandResult{}, err
        }
        // Раунд 32: аукционные подарки импортируются СО СВОИМ пулом атрибутов
        // всегда (модели/узоры/фоны обязаны попасть в базу, и должна создаваться
        // ревизия коллекции), даже если галочка «включить коллектив» снята —
        // у аукционных подарков upgrade_stars=0 (бесплатное улучшение), и раньше
        // CanUpgrade=false прятал галочку, оставляя импорт без ревизии коллекции.
        if bundle.Gift.Auction && !req.IncludeCollectible {
                if full, bundleErr := s.officialGifts.Bundle(ctx, sourceID, true); bundleErr == nil && full.Collectible != nil {
                        bundle = full
                }
        }
        includeCollectible := req.IncludeCollectible || (bundle.Gift.Auction && bundle.Collectible != nil)
        if req.Title = strings.TrimSpace(req.Title); req.Title == "" {
                req.Title = strings.TrimSpace(bundle.Gift.Title)
                if req.Title == "" {
                        req.Title = "Official gift " + req.SourceGiftID
                }
        }
        if req.Stars <= 0 {
                req.Stars = bundle.Gift.Stars
        }
        if req.ConvertStars < 0 || req.ConvertStars > req.Stars || len([]rune(req.Title)) > domain.MaxStarGiftTitleRunes {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        if req.UpgradeStars <= 0 {
                req.UpgradeStars = bundle.Gift.UpgradeStars
        }
        if req.SupplyTotal <= 0 {
                req.SupplyTotal = bundle.Gift.AvailabilityTotal
                if req.SupplyTotal <= 0 {
                        // Official unlimited gifts do not carry availability_total. Their
                        // upgrade_variants is the complete model/pattern/backdrop combination
                        // count and is the only finite capacity supplied by the snapshot.
                        // Falling back to one made the first collectible exhaust the entire
                        // locally imported pool.
                        req.SupplyTotal = bundle.Gift.UpgradeVariants
                }
        }
        if req.SlugPrefix = strings.ToLower(strings.TrimSpace(req.SlugPrefix)); req.SlugPrefix == "" {
                req.SlugPrefix = "official-" + req.SourceGiftID
        }

        baseAnimation, err := s.gifts.PrepareOfficialAnimation(bundle.BaseDocument.FileName, bundle.BaseDocument.Data)
        if err != nil {
                return CommandResult{}, fmt.Errorf("prepare official gift animation: %w", err)
        }
        assetHashes := []string{bundle.BaseDocument.SHA256}
        rarityCounts := map[string]int{}
        var background *domain.StarGiftBackground
        if bundle.Gift.Background != nil {
                background = &domain.StarGiftBackground{
                        CenterColor: bundle.Gift.Background.CenterColor,
                        EdgeColor:   bundle.Gift.Background.EdgeColor,
                        TextColor:   bundle.Gift.Background.TextColor,
                }
        }
        var collectible *domain.StarGiftCollectibleWrite
        if includeCollectible {
                if bundle.Collectible == nil {
                        return CommandResult{}, domain.ErrStarGiftCollectibleInvalid
                }
                models := make([]domain.StarGiftCollectibleAttribute, 0, len(bundle.Collectible.Models))
                for index, value := range bundle.Collectible.Models {
                        animation, err := s.gifts.PrepareOfficialAnimation(value.Document.FileName, value.Document.Data)
                        if err != nil {
                                return CommandResult{}, fmt.Errorf("prepare official model %q: %w", value.Name, err)
                        }
                        rarityKind, permille, err := officialRarity(value.Rarity)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        models = append(models, domain.StarGiftCollectibleAttribute{Kind: domain.StarGiftCollectibleModel,
                                Name: strings.TrimSpace(value.Name), RarityKind: rarityKind, RarityPermille: permille,
                                Crafted: value.Crafted, OfficialDocumentID: value.DocumentID, SortOrder: index, Animation: &animation})
                        assetHashes = append(assetHashes, value.Document.SHA256)
                        rarityCounts[string(rarityKind)]++
                }
                patterns := make([]domain.StarGiftCollectibleAttribute, 0, len(bundle.Collectible.Patterns))
                for index, value := range bundle.Collectible.Patterns {
                        animation, err := s.gifts.PrepareOfficialAnimation(value.Document.FileName, value.Document.Data)
                        if err != nil {
                                return CommandResult{}, fmt.Errorf("prepare official pattern %q: %w", value.Name, err)
                        }
                        rarityKind, permille, err := officialRarity(value.Rarity)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        patterns = append(patterns, domain.StarGiftCollectibleAttribute{Kind: domain.StarGiftCollectiblePattern,
                                Name: strings.TrimSpace(value.Name), RarityKind: rarityKind, RarityPermille: permille,
                                OfficialDocumentID: value.DocumentID, SortOrder: index, Animation: &animation})
                        assetHashes = append(assetHashes, value.Document.SHA256)
                        rarityCounts[string(rarityKind)]++
                }
                backdrops := make([]domain.StarGiftCollectibleAttribute, 0, len(bundle.Collectible.Backdrops))
                for index, value := range bundle.Collectible.Backdrops {
                        rarityKind, permille, err := officialRarity(value.Rarity)
                        if err != nil {
                                return CommandResult{}, err
                        }
                        backdrops = append(backdrops, domain.StarGiftCollectibleAttribute{Kind: domain.StarGiftCollectibleBackdrop,
                                Name: strings.TrimSpace(value.Name), BackdropID: value.BackdropID, CenterColor: value.CenterColor,
                                EdgeColor: value.EdgeColor, PatternColor: value.PatternColor, TextColor: value.TextColor,
                                RarityKind: rarityKind, RarityPermille: permille, SortOrder: index})
                        rarityCounts[string(rarityKind)]++
                }
                collectible = &domain.StarGiftCollectibleWrite{GiftID: req.GiftID, UpgradeStars: req.UpgradeStars,
                        SupplyTotal: req.SupplyTotal, SlugPrefix: req.SlugPrefix, Models: models, Patterns: patterns, Backdrops: backdrops,
                        Actor: req.Actor, CommandID: req.CommandID, OfficialGiftID: sourceID,
                        SourceManifestSHA256: append([]byte(nil), bundle.ManifestSHA256...)}
                validation := *collectible
                if validation.GiftID == 0 {
                        validation.GiftID = 1
                }
                if err := domain.ValidateStarGiftCollectibleDraft(validation); err != nil {
                        return CommandResult{}, err
                }
        }
        req.ManifestSHA256 = hex.EncodeToString(bundle.ManifestSHA256)
        sort.Strings(assetHashes)
        req.AssetSHA256 = assetHashes
        write := domain.StarGiftCatalogBundleWrite{Catalog: domain.StarGiftCatalogWrite{
                GiftID: req.GiftID, Title: req.Title, Stars: req.Stars, ConvertStars: req.ConvertStars,
                Enabled: req.Enabled, SortOrder: req.SortOrder, Animation: baseAnimation, Actor: req.Actor, CommandID: req.CommandID,
                OfficialGiftID: sourceID, SourceManifestSHA256: append([]byte(nil), bundle.ManifestSHA256...),
                OfficialSourceJSON: append([]byte(nil), bundle.SourceJSON...),
                // The snapshot describes Telegram's global market, not this deployment's
                // inventory. Keep the complete source JSON as provenance, while publishing
                // regular official imports as a fresh, locally purchasable catalog entry.
                // Local resale counters and sale dates are derived by lifecycle writes.
                Limited: false, SoldOut: false, Birthday: bundle.Gift.Birthday,
                RequirePremium: bundle.Gift.RequirePremium, LimitedPerUser: bundle.Gift.LimitedPerUser,
                PeerColorAvailable: bundle.Gift.PeerColorAvailable, Auction: bundle.Gift.Auction,
                AvailabilityRemains: 0, AvailabilityTotal: 0,
                AvailabilityResale: 0, FirstSaleDate: 0,
                LastSaleDate: 0, ResellMinStars: 0,
                PerUserTotal: bundle.Gift.PerUserTotal, LockedUntilDate: bundle.Gift.LockedUntilDate,
                AuctionSlug: bundle.Gift.AuctionSlug, GiftsPerRound: bundle.Gift.GiftsPerRound,
                AuctionStartDate: bundle.Gift.AuctionStartDate, UpgradeVariants: bundle.Gift.UpgradeVariants,
                Background: background,
        }, Collectible: collectible}
        // Раунд 31: настройки выпуска из админки (количество, «кем выпущено»,
        // лимит-на-пользователя, birthday, премиум, дата разблокировки). Значения
        // запроса замещают данные снимка; нулевые счётчики = без ограничений.
        catalog := &write.Catalog
        if err := applyStarGiftIssueSettings(catalog, req.AvailabilityTotal, req.AvailabilityRemains,
                req.PerUserTotal, req.LockedUntilDate, req.ReleasedByType, req.ReleasedByID,
                req.Birthday, req.RequirePremium); err != nil {
                return CommandResult{}, err
        }
        // Раунд 31 (фикс SQLSTATE 23514): аукционные подарки из снимка падали на
        // констрейнте star_gift_catalog_revision_auction_check — импорт жёстко
        // публиковал Limited:false и нулевые счётчики, а констрейнт требует
        // auction => limited AND slug<>'' AND gifts_per_round>0 AND
        // auction_start_date>0 AND availability_total>0 (supply_check). Достраиваем
        // аукционные атрибуты: значения снимка приоритетны, недостающие —
        // безопасные дефолты (поставка = минимум один раунд, старт = сейчас).
        if bundle.Gift.Auction {
                catalog.Limited = true
                if catalog.AvailabilityTotal <= 0 {
                        supply := bundle.Gift.AvailabilityTotal
                        if supply <= 0 {
                                supply = bundle.Gift.GiftsPerRound
                        }
                        if supply <= 0 {
                                supply = 1
                        }
                        catalog.AvailabilityTotal = supply
                }
                if catalog.AvailabilityRemains <= 0 {
                        catalog.AvailabilityRemains = catalog.AvailabilityTotal
                }
                if strings.TrimSpace(catalog.AuctionSlug) == "" {
                        catalog.AuctionSlug = bundle.Gift.AuctionSlug
                }
                if strings.TrimSpace(catalog.AuctionSlug) == "" {
                        catalog.AuctionSlug = "official-" + req.SourceGiftID
                }
                if catalog.GiftsPerRound <= 0 {
                        catalog.GiftsPerRound = bundle.Gift.GiftsPerRound
                }
                if catalog.GiftsPerRound <= 0 {
                        catalog.GiftsPerRound = 1
                }
                if catalog.AuctionStartDate <= 0 {
                        catalog.AuctionStartDate = bundle.Gift.AuctionStartDate
                }
                if catalog.AuctionStartDate <= 0 {
                        catalog.AuctionStartDate = int(s.now().Unix())
                }
        }
        // Раунд 32: явные настройки аукциона из запроса — финальный авторитет;
        // nil/пустые сохраняют значения снимка (достроенные блоком выше).
        if err := applyStarGiftAuctionSettings(catalog, req.Auction, req.AuctionSlug, req.GiftsPerRound, req.AuctionStartDate); err != nil {
                return CommandResult{}, err
        }
        catalog.Whitelist = starGiftWhitelistWrite(req.Whitelist)
        return s.runCommand(ctx, req.CommandMeta, ActionImportOfficialStarGift, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"source_gift_id": req.SourceGiftID, "gift_id": strconv.FormatInt(req.GiftID, 10),
                        "manifest_sha256": req.ManifestSHA256, "title": req.Title, "stars": strconv.FormatInt(req.Stars, 10),
                        "convert_stars": strconv.FormatInt(req.ConvertStars, 10), "include_collectible": includeCollectible,
                        "verified_asset_count": len(assetHashes), "rarity_counts": rarityCounts,
                        "official_limited": bundle.Gift.Limited, "official_sold_out": bundle.Gift.SoldOut,
                        "official_auction": bundle.Gift.Auction, "official_birthday": bundle.Gift.Birthday,
                        "official_require_premium":      bundle.Gift.RequirePremium,
                        "official_availability_remains": bundle.Gift.AvailabilityRemains,
                        "official_availability_total":   bundle.Gift.AvailabilityTotal,
                        "official_availability_resale":  bundle.Gift.AvailabilityResale,
                }
                for key, value := range starGiftIssueDetails(catalog) {
                        details[key] = value
                }
                for key, value := range starGiftAuctionDetails(catalog) {
                        details[key] = value
                }
                if catalog.Whitelist != nil {
                        details["whitelist"] = map[string]any{
                                "apply": catalog.Whitelist.Apply, "allowed_buyers": len(catalog.Whitelist.AllowedBuyers),
                                "hidden": catalog.Whitelist.Hidden, "numbered": catalog.Whitelist.Numbered,
                                "disallow_upgrades": catalog.Whitelist.DisallowUpgrades, "disallow_resell": catalog.Whitelist.DisallowResell,
                        }
                }
                if bundle.Collectible != nil {
                        details["models"] = len(bundle.Collectible.Models)
                        details["patterns"] = len(bundle.Collectible.Patterns)
                        details["backdrops"] = len(bundle.Collectible.Backdrops)
                        crafted := 0
                        for _, model := range bundle.Collectible.Models {
                                if model.Crafted {
                                        crafted++
                                }
                        }
                        details["crafted_models"] = crafted
                }
                if req.DryRun {
                        return CommandResult{Message: "official star gift bundle validated", Details: details}, nil
                }
                result, err := s.gifts.CreateCatalogBundle(ctx, write)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["gift_id"] = strconv.FormatInt(result.Catalog.Gift.ID, 10)
                details["catalog_revision_id"] = strconv.FormatInt(result.Catalog.Gift.RevisionID, 10)
                if result.Collectible != nil {
                        details["collectible_revision_id"] = strconv.FormatInt(result.Collectible.ID, 10)
                        details["collectible_revision"] = result.Collectible.Revision
                }
                return CommandResult{Message: "official star gift bundle imported", Details: details}, nil
        })
}

// UpdateStarGiftSettings — редактирование ВСЕХ параметров существующего подарка
// без загрузки новой анимации (раунд 32): название/цены/сортировка/включение,
// настройки выпуска, аукцион и вайтлист. Анимационные столбцы копируются из
// текущей активной ревизии, параметры публикуются как НОВАЯ ревизия (release
// facts неизменяемы по дизайну каталога), агрегат star_gift_catalog обновляется.
func (s *Service) UpdateStarGiftSettings(ctx context.Context, req UpdateStarGiftSettingsRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil {
                return CommandResult{}, fmt.Errorf("star gift service is not configured")
        }
        if req.GiftID <= 0 || req.Stars <= 0 || req.ConvertStars < 0 || req.ConvertStars > req.Stars ||
                req.SortOrder < math.MinInt32 || req.SortOrder > math.MaxInt32 ||
                len([]rune(strings.TrimSpace(req.Title))) > domain.MaxStarGiftTitleRunes {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        write := domain.StarGiftCatalogSettingsWrite{
                GiftID: req.GiftID, Title: strings.TrimSpace(req.Title), Stars: req.Stars, ConvertStars: req.ConvertStars,
                Enabled: req.Enabled, SortOrder: req.SortOrder, Actor: req.Actor, CommandID: req.CommandID,
        }
        if err := applyStarGiftIssueSettingsWrite(&write, req.AvailabilityTotal, req.AvailabilityRemains,
                req.PerUserTotal, req.LockedUntilDate, req.ReleasedByType, req.ReleasedByID,
                req.Birthday, req.RequirePremium); err != nil {
                return CommandResult{}, err
        }
        // Раунд 32: аукцион — из запроса. Поля write по умолчанию нулевые, поэтому
        // nil-настройки = «не аукцион»; включённый аукцион требует все три поля.
        if err := applyStarGiftAuctionWrite(&write, req.Auction, req.AuctionSlug, req.GiftsPerRound, req.AuctionStartDate); err != nil {
                return CommandResult{}, err
        }
        write.Whitelist = starGiftWhitelistWrite(req.Whitelist)
        // Раунд 34: в окне редактирования можно загрузить новую анимацию с
        // предпросмотром; без файла команда меняет только настройки (анимация
        // копируется из активной ревизии внутри postgres-адаптера).
        if len(req.Data) > 0 {
                animation, err := s.gifts.PrepareAnimation(req.FileName, req.Data)
                if err != nil {
                        return CommandResult{}, err
                }
                write.Animation = &animation
        }
        return s.runCommand(ctx, req.CommandMeta, ActionUpdateStarGiftSettings, req.GiftID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"gift_id": strconv.FormatInt(req.GiftID, 10), "title": write.Title,
                        "stars": strconv.FormatInt(req.Stars, 10), "convert_stars": strconv.FormatInt(req.ConvertStars, 10),
                        "enabled": req.Enabled, "sort_order": req.SortOrder,
                }
                for key, value := range starGiftIssueSettingsDetails(&write) {
                        details[key] = value
                }
                for key, value := range starGiftAuctionWriteDetails(&write) {
                        details[key] = value
                }
                if write.Whitelist != nil {
                        details["whitelist"] = map[string]any{
                                "apply": write.Whitelist.Apply, "allowed_buyers": len(write.Whitelist.AllowedBuyers),
                                "hidden": write.Whitelist.Hidden, "numbered": write.Whitelist.Numbered,
                                "disallow_upgrades": write.Whitelist.DisallowUpgrades, "disallow_resell": write.Whitelist.DisallowResell,
                        }
                }
                if req.DryRun {
                        return CommandResult{Message: "star gift settings validated", Details: details}, nil
                }
                if write.Animation != nil {
                        details["animation_replaced"] = true
                        details["animation_sha256"] = hex.EncodeToString(write.Animation.SHA256)
                }
                entry, err := s.gifts.UpdateCatalogSettings(ctx, write)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["gift_id"] = strconv.FormatInt(entry.Gift.ID, 10)
                details["revision_id"] = strconv.FormatInt(entry.Gift.RevisionID, 10)
                details["revision"] = entry.Revision
                return CommandResult{Message: "star gift settings updated", Details: details}, nil
        })
}

// SetStarGiftAuctionSettings — настройки рабочего аукциона (star_gift_auctions):
// длительности раундов, режим повышения ставки, продления, минимум, границы,
// статус. Отсутствующая строка создаётся из активной ревизии автоматически.
func (s *Service) SetStarGiftAuctionSettings(ctx context.Context, req SetStarGiftAuctionSettingsRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil {
                return CommandResult{}, fmt.Errorf("star gift service is not configured")
        }
        if req.GiftID <= 0 {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        write := domain.StarGiftAuctionRuntimeWrite{
                GiftID: req.GiftID, RoundDuration: req.RoundDuration, RoundDurationsJSON: req.RoundDurationsJSON,
                RaiseMinBid: req.RaiseMinBid, RoundExtendsJSON: req.RoundExtendsJSON, MinBidAmount: req.MinBidAmount,
                StartDate: req.StartDate, EndDate: req.EndDate, TotalRounds: req.TotalRounds,
                GiftsLeft: req.GiftsLeft, LastGiftNum: req.LastGiftNum, Status: req.Status,
                Actor: req.Actor, CommandID: req.CommandID,
        }
        // Валидация до runCommand (включая dry-run) зеркалит проверки в
        // postgres-адаптере: статус и JSON-поля отклоняются до записи.
        if status := strings.ToLower(strings.TrimSpace(write.Status)); status != "" &&
                status != "pending" && status != "active" && status != "completed" && status != "cancelled" {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        for _, raw := range []string{write.RoundDurationsJSON, write.RoundExtendsJSON} {
                trimmed := strings.TrimSpace(raw)
                if trimmed == "" || trimmed == "null" {
                        continue
                }
                if !json.Valid([]byte(trimmed)) {
                        return CommandResult{}, domain.ErrStarGiftInvalid
                }
        }
        if write.RoundDuration != nil && *write.RoundDuration <= 0 ||
                write.MinBidAmount != nil && *write.MinBidAmount <= 0 ||
                write.StartDate != nil && *write.StartDate <= 0 ||
                write.EndDate != nil && *write.EndDate <= 0 ||
                write.TotalRounds != nil && *write.TotalRounds <= 0 ||
                write.GiftsLeft != nil && *write.GiftsLeft < 0 ||
                write.LastGiftNum != nil && *write.LastGiftNum < 0 {
                return CommandResult{}, domain.ErrStarGiftInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStarGiftAuction, req.GiftID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"gift_id": strconv.FormatInt(req.GiftID, 10)}
                if req.RoundDuration != nil {
                        details["round_duration"] = *req.RoundDuration
                }
                if raw := strings.TrimSpace(req.RoundDurationsJSON); raw != "" {
                        details["round_durations"] = raw
                }
                if req.RaiseMinBid != nil {
                        details["raise_min_bid"] = *req.RaiseMinBid
                }
                if raw := strings.TrimSpace(req.RoundExtendsJSON); raw != "" {
                        details["round_extends"] = raw
                }
                if req.MinBidAmount != nil {
                        details["min_bid_amount"] = strconv.FormatInt(*req.MinBidAmount, 10)
                }
                if req.StartDate != nil {
                        details["start_date"] = *req.StartDate
                }
                if req.EndDate != nil {
                        details["end_date"] = *req.EndDate
                }
                if req.TotalRounds != nil {
                        details["total_rounds"] = *req.TotalRounds
                }
                if req.GiftsLeft != nil {
                        details["gifts_left"] = *req.GiftsLeft
                }
                if req.LastGiftNum != nil {
                        details["last_gift_num"] = *req.LastGiftNum
                }
                if status := strings.TrimSpace(req.Status); status != "" {
                        details["status"] = strings.ToLower(status)
                }
                if req.DryRun {
                        return CommandResult{Message: "star gift auction settings validated", Details: details}, nil
                }
                state, err := s.gifts.SetStarGiftAuctionSettings(ctx, write)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["version"] = state.Version
                details["status"] = map[string]any{"current_round": state.CurrentRound, "total_rounds": state.TotalRounds}
                return CommandResult{Message: "star gift auction settings applied", Details: details}, nil
        })
}

func officialRarity(value officialgifts.Rarity) (domain.StarGiftAttributeRarityKind, int, error) {
        kind := domain.StarGiftAttributeRarityKind(strings.ToLower(strings.TrimSpace(value.Kind)))
        if !kind.Valid() {
                return "", 0, domain.ErrStarGiftCollectibleInvalid
        }
        if kind == domain.StarGiftRarityPermille {
                if value.Permille == nil || *value.Permille <= 0 || *value.Permille > 1000 {
                        return "", 0, domain.ErrStarGiftCollectibleInvalid
                }
                return kind, *value.Permille, nil
        }
        if value.Permille != nil {
                return "", 0, domain.ErrStarGiftCollectibleInvalid
        }
        return kind, 0, nil
}

func (s *Service) PublishStarGiftCollectibles(ctx context.Context, req PublishStarGiftCollectiblesRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil {
                return CommandResult{}, fmt.Errorf("star gift service is not configured")
        }
        // Раунд 33: именованная редкость (крафтовые модели). Разрешена только для
        // моделей — констрейнт star_gift_collectible_model_rarity_check требует
        // для не-permille видов rarity_permille IS NULL и crafted=true; узоры и
        // фоны остаются permille-весами обычного апгрейда.
        resolveRarity := func(kind domain.StarGiftCollectibleAttributeKind, rarityKind string, permille int) (domain.StarGiftAttributeRarityKind, int, bool, error) {
                normalized := strings.ToLower(strings.TrimSpace(rarityKind))
                if normalized == "" || normalized == string(domain.StarGiftRarityPermille) {
                        if permille <= 0 {
                                return "", 0, false, fmt.Errorf("%w: %s rarity_permille is required", domain.ErrStarGiftCollectibleInvalid, kind)
                        }
                        return domain.StarGiftRarityPermille, permille, false, nil
                }
                named := domain.StarGiftAttributeRarityKind(normalized)
                if !named.Valid() || named == domain.StarGiftRarityPermille {
                        return "", 0, false, fmt.Errorf("%w: unknown rarity_kind %q", domain.ErrStarGiftCollectibleInvalid, rarityKind)
                }
                if kind != domain.StarGiftCollectibleModel {
                        return "", 0, false, fmt.Errorf("%w: rarity_kind %q is only allowed for models", domain.ErrStarGiftCollectibleInvalid, rarityKind)
                }
                return named, 0, true, nil
        }
        // Раунд 37: активная ревизия подарка (если есть) — источник правки строк
        // «на месте»: записи с attribute_id обновляются в тех же строках, что
        // сохраняет ссылки выпущенных подарков.
        activeRevision, hasActive, activeErr := s.gifts.ActiveCollectibleRevision(ctx, req.GiftID)
        if activeErr != nil {
                return CommandResult{}, activeErr
        }
        // Раунд 33: копирование атрибутов из другой ревизии (та же ревизия этого
        // подарка — «правка существующей ревизии», или любой другой подарок).
        // Копированная запись ссылается на существующий документ: файл не
        // загружается, метаданные анимации (JSON/SHA-256/габариты/источник)
        // переносятся из ревизии-источника, документ и blob переиспользуются
        // (ReuseDocument). Название/редкость/порядок берутся из запроса — их
        // можно править поверх копии.
        // Раунд 34: источники копирования кэшируются по id — каждая запись может
        // ссылаться на СВОЮ ревизию (копирование блоками из разных ревизий).
        sources := map[int64]domain.StarGiftCollectibleRevision{}
        loadCopySource := func(revisionID int64) (domain.StarGiftCollectibleRevision, error) {
                if revision, ok := sources[revisionID]; ok {
                        return revision, nil
                }
                revision, err := s.gifts.CollectibleRevision(ctx, revisionID)
                if err != nil {
                        return domain.StarGiftCollectibleRevision{}, fmt.Errorf("load copy source revision: %w", err)
                }
                sources[revisionID] = revision
                return revision, nil
        }
        resolveCopy := func(kind domain.StarGiftCollectibleAttributeKind, upload StarGiftCollectibleAnimationUpload) (domain.StarGiftCollectibleAttribute, bool, error) {
                if upload.CopyDocumentID <= 0 {
                        return domain.StarGiftCollectibleAttribute{}, false, nil
                }
                sourceRevisionID := upload.CopyFromRevisionID
                if sourceRevisionID <= 0 {
                        sourceRevisionID = req.CopyFromRevisionID
                }
                if sourceRevisionID <= 0 {
                        return domain.StarGiftCollectibleAttribute{}, false, fmt.Errorf("%w: copy_document_id requires copy_from_revision_id", domain.ErrStarGiftCollectibleInvalid)
                }
                source, err := loadCopySource(sourceRevisionID)
                if err != nil {
                        return domain.StarGiftCollectibleAttribute{}, false, err
                }
                var pool []domain.StarGiftCollectibleAttribute
                switch kind {
                case domain.StarGiftCollectibleModel:
                        pool = source.Models
                case domain.StarGiftCollectiblePattern:
                        pool = source.Patterns
                default:
                        return domain.StarGiftCollectibleAttribute{}, false, domain.ErrStarGiftCollectibleInvalid
                }
                for _, candidate := range pool {
                        if candidate.Document == nil || candidate.Document.ID != upload.CopyDocumentID {
                                continue
                        }
                        rarity, permille, crafted, err := resolveRarity(kind, upload.RarityKind, upload.RarityPermille)
                        if err != nil {
                                // Копия без явной редкости наследует значения источника.
                                if upload.RarityKind == "" && upload.RarityPermille <= 0 {
                                        rarity, permille, crafted = candidate.RarityKind, candidate.RarityPermille, candidate.Crafted
                                } else {
                                        return domain.StarGiftCollectibleAttribute{}, false, err
                                }
                        }
                        name := strings.TrimSpace(upload.Name)
                        if name == "" {
                                name = candidate.Name
                        }
                        copied := candidate
                        copied.ID = 0
                        copied.CollectibleRevisionID = 0
                        copied.Kind = kind
                        copied.Name = name
                        copied.RarityKind = rarity
                        copied.RarityPermille = permille
                        copied.Crafted = crafted
                        copied.SortOrder = upload.SortOrder
                        copied.OfficialDocumentID = 0
                        copied.ReuseDocument = true
                        copied.Blob = nil
                        return copied, true, nil
                }
                return domain.StarGiftCollectibleAttribute{}, false, fmt.Errorf("%w: copy source %s document %d not found in revision %d",
                        domain.ErrStarGiftCollectibleInvalid, kind, upload.CopyDocumentID, sourceRevisionID)
        }
        // Раунд 37: правка строки активной ревизии. Запись с attribute_id>0
        // обязана ссылаться на строку АКТИВНОЙ ревизии этого подарка; файл
        // опционален — без него документ и метаданные анимации берутся из
        // существующей строки (ReuseDocument), с файлом анимация заменяется
        // (документ перезаписывается на новый в материализации).
        resolveUpdate := func(kind domain.StarGiftCollectibleAttributeKind, upload StarGiftCollectibleAnimationUpload) (domain.StarGiftCollectibleAttribute, error) {
                if !hasActive {
                        return domain.StarGiftCollectibleAttribute{}, fmt.Errorf(
                                "%w: attribute_id %d without an active revision of gift %d",
                                domain.ErrStarGiftCollectibleInvalid, upload.AttributeID, req.GiftID)
                }
                var pool []domain.StarGiftCollectibleAttribute
                switch kind {
                case domain.StarGiftCollectibleModel:
                        pool = activeRevision.Models
                case domain.StarGiftCollectiblePattern:
                        pool = activeRevision.Patterns
                default:
                        return domain.StarGiftCollectibleAttribute{}, domain.ErrStarGiftCollectibleInvalid
                }
                for _, candidate := range pool {
                        if candidate.ID != upload.AttributeID {
                                continue
                        }
                        rarity, permille, crafted, err := resolveRarity(kind, upload.RarityKind, upload.RarityPermille)
                        if err != nil {
                                // Без явной редкости строка сохраняет текущую.
                                if upload.RarityKind == "" && upload.RarityPermille <= 0 {
                                        rarity, permille, crafted = candidate.RarityKind, candidate.RarityPermille, candidate.Crafted
                                } else {
                                        return domain.StarGiftCollectibleAttribute{}, err
                                }
                        }
                        name := strings.TrimSpace(upload.Name)
                        if name == "" {
                                name = candidate.Name
                        }
                        updated := candidate
                        updated.Kind = kind
                        updated.Name = name
                        updated.RarityKind = rarity
                        updated.RarityPermille = permille
                        updated.Crafted = crafted
                        updated.SortOrder = upload.SortOrder
                        if strings.TrimSpace(upload.FileKey) == "" || len(upload.Data) == 0 {
                                // Анимация не меняется: документ/blob/метаданные из строки.
                                updated.ReuseDocument = true
                                updated.Blob = nil
                                return updated, nil
                        }
                        animation, err := s.gifts.PrepareAnimation(upload.FileName, upload.Data)
                        if err != nil {
                                return domain.StarGiftCollectibleAttribute{}, fmt.Errorf("prepare %s %q: %w", kind, upload.Name, err)
                        }
                        upload.ContentSHA = hex.EncodeToString(animation.SHA256)
                        updated.Animation = &animation
                        updated.Document = nil
                        updated.Blob = nil
                        updated.ReuseDocument = false
                        return updated, nil
                }
                return domain.StarGiftCollectibleAttribute{}, fmt.Errorf(
                        "%w: %s attribute %d not found in active revision %d of gift %d",
                        domain.ErrStarGiftCollectibleInvalid, kind, upload.AttributeID, activeRevision.ID, req.GiftID)
        }
        buildAttributes := func(kind domain.StarGiftCollectibleAttributeKind, uploads []StarGiftCollectibleAnimationUpload) ([]domain.StarGiftCollectibleAttribute, error) {
                attributes := make([]domain.StarGiftCollectibleAttribute, 0, len(uploads))
                for i := range uploads {
                        if uploads[i].AttributeID > 0 {
                                updated, err := resolveUpdate(kind, uploads[i])
                                if err != nil {
                                        return nil, err
                                }
                                attributes = append(attributes, updated)
                                continue
                        }
                        copied, isCopy, err := resolveCopy(kind, uploads[i])
                        if err != nil {
                                return nil, err
                        }
                        if isCopy {
                                attributes = append(attributes, copied)
                                continue
                        }
                        animation, err := s.gifts.PrepareAnimation(uploads[i].FileName, uploads[i].Data)
                        if err != nil {
                                return nil, fmt.Errorf("prepare %s %q: %w", kind, uploads[i].Name, err)
                        }
                        uploads[i].ContentSHA = hex.EncodeToString(animation.SHA256)
                        rarity, permille, crafted, err := resolveRarity(kind, uploads[i].RarityKind, uploads[i].RarityPermille)
                        if err != nil {
                                return nil, err
                        }
                        attributes = append(attributes, domain.StarGiftCollectibleAttribute{
                                Kind: kind, Name: strings.TrimSpace(uploads[i].Name), RarityKind: rarity,
                                RarityPermille: permille, Crafted: crafted,
                                SortOrder: uploads[i].SortOrder, Animation: &animation,
                        })
                }
                return attributes, nil
        }
        models, err := buildAttributes(domain.StarGiftCollectibleModel, req.Models)
        if err != nil {
                return CommandResult{}, err
        }
        patterns, err := buildAttributes(domain.StarGiftCollectiblePattern, req.Patterns)
        if err != nil {
                return CommandResult{}, err
        }
        backdrops := make([]domain.StarGiftCollectibleAttribute, len(req.Backdrops))
        for i, backdrop := range req.Backdrops {
                rarity, permille, crafted, err := resolveRarity(domain.StarGiftCollectibleBackdrop, "", backdrop.RarityPermille)
                if err != nil {
                        return CommandResult{}, err
                }
                _ = crafted
                row := domain.StarGiftCollectibleAttribute{
                        Kind: domain.StarGiftCollectibleBackdrop, Name: strings.TrimSpace(backdrop.Name), BackdropID: backdrop.BackdropID,
                        CenterColor: backdrop.CenterColor, EdgeColor: backdrop.EdgeColor, PatternColor: backdrop.PatternColor,
                        TextColor: backdrop.TextColor, RarityKind: rarity,
                        RarityPermille: permille, SortOrder: backdrop.SortOrder,
                }
                // Раунд 37: правка строки фона активной ревизии «на месте».
                if backdrop.AttributeID > 0 {
                        if !hasActive {
                                return CommandResult{}, fmt.Errorf(
                                        "%w: backdrop attribute_id %d without an active revision of gift %d",
                                        domain.ErrStarGiftCollectibleInvalid, backdrop.AttributeID, req.GiftID)
                        }
                        matched := false
                        for _, candidate := range activeRevision.Backdrops {
                                if candidate.ID != backdrop.AttributeID {
                                        continue
                                }
                                matched = true
                                if row.Name == "" {
                                        row.Name = candidate.Name
                                }
                                break
                        }
                        if !matched {
                                return CommandResult{}, fmt.Errorf(
                                        "%w: backdrop attribute %d not found in active revision %d of gift %d",
                                        domain.ErrStarGiftCollectibleInvalid, backdrop.AttributeID, activeRevision.ID, req.GiftID)
                        }
                        row.ID = backdrop.AttributeID
                }
                backdrops[i] = row
        }
        write := domain.StarGiftCollectibleWrite{
                GiftID: req.GiftID, UpgradeStars: req.UpgradeStars, SupplyTotal: req.SupplyTotal,
                SlugPrefix: strings.ToLower(strings.TrimSpace(req.SlugPrefix)), Models: models, Patterns: patterns, Backdrops: backdrops,
                Actor: req.Actor, CommandID: req.CommandID,
        }
        if err := domain.ValidateStarGiftCollectibleDraft(write); err != nil {
                return CommandResult{}, err
        }
        // Persist normalized content hashes in the command payload so retries with changed files are
        // rejected by the shared idempotency boundary even though raw file bytes are not audit-logged.
        // Скопированные записи не несут анимации — их ContentSHA остаётся пустым.
        for i := range req.Models {
                if req.Models[i].CopyDocumentID > 0 || req.Models[i].AttributeID > 0 && req.Models[i].FileKey == "" || models[i].Animation == nil {
                        continue
                }
                req.Models[i].ContentSHA = hex.EncodeToString(models[i].Animation.SHA256)
        }
        for i := range req.Patterns {
                if req.Patterns[i].CopyDocumentID > 0 || req.Patterns[i].AttributeID > 0 && req.Patterns[i].FileKey == "" || patterns[i].Animation == nil {
                        continue
                }
                req.Patterns[i].ContentSHA = hex.EncodeToString(patterns[i].Animation.SHA256)
        }
        copiedModels, craftedModels := 0, 0
        for _, attribute := range models {
                if attribute.ReuseDocument {
                        copiedModels++
                }
                if attribute.Crafted {
                        craftedModels++
                }
        }
        copiedPatterns := 0
        for _, attribute := range patterns {
                if attribute.ReuseDocument {
                        copiedPatterns++
                }
        }
        return s.runCommand(ctx, req.CommandMeta, ActionPublishGiftCollectibles, 0, domain.Peer{}, req, func() (CommandResult, error) {
                updatedModels, updatedPatterns, updatedBackdrops := 0, 0, 0
                for i := range req.Models {
                        if req.Models[i].AttributeID > 0 {
                                updatedModels++
                        }
                }
                for i := range req.Patterns {
                        if req.Patterns[i].AttributeID > 0 {
                                updatedPatterns++
                        }
                }
                for i := range req.Backdrops {
                        if req.Backdrops[i].AttributeID > 0 {
                                updatedBackdrops++
                        }
                }
                details := map[string]any{
                        "gift_id": strconv.FormatInt(req.GiftID, 10), "upgrade_stars": strconv.FormatInt(req.UpgradeStars, 10),
                        "supply_total": req.SupplyTotal,
                        "slug_prefix":  write.SlugPrefix, "models": collectibleUploadDetails(req.Models),
                        "patterns": collectibleUploadDetails(req.Patterns), "backdrops": len(req.Backdrops),
                        "copied_models": copiedModels, "copied_patterns": copiedPatterns, "crafted_models": craftedModels,
                        "updated_models": updatedModels, "updated_patterns": updatedPatterns, "updated_backdrops": updatedBackdrops,
                }
                if hasActive {
                        details["sync_revision_id"] = strconv.FormatInt(activeRevision.ID, 10)
                        details["sync_revision"] = activeRevision.Revision
                }
                if req.CopyFromRevisionID > 0 {
                        details["copy_from_revision_id"] = strconv.FormatInt(req.CopyFromRevisionID, 10)
                }
                if req.DryRun {
                        return CommandResult{Message: "star gift collectible pool validated", Details: details}, nil
                }
                revision, err := s.gifts.CreateCollectibleRevision(ctx, write)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["revision_id"] = strconv.FormatInt(revision.ID, 10)
                details["revision"] = revision.Revision
                details["published"] = revision.Published
                // Раунд 37: произведение количеств атрибутов (модели × узоры × фоны),
                // записанное в ревизию для отображения количества вариантов NFT.
                details["upgrade_variants"] = revision.UpgradeVariants
                return CommandResult{Message: "star gift collectible pool published", Details: details}, nil
        })
}

func collectibleUploadDetails(uploads []StarGiftCollectibleAnimationUpload) []map[string]any {
        details := make([]map[string]any, 0, len(uploads))
        for _, upload := range uploads {
                entry := map[string]any{
                        "name": strings.TrimSpace(upload.Name), "rarity_permille": upload.RarityPermille,
                        "sort_order": upload.SortOrder, "source_name": upload.FileName, "sha256": upload.ContentSHA,
                }
                if kind := strings.ToLower(strings.TrimSpace(upload.RarityKind)); kind != "" && kind != "permille" {
                        entry["rarity_kind"] = kind
                        entry["crafted"] = true
                }
                if upload.CopyDocumentID > 0 {
                        entry["copy_document_id"] = strconv.FormatInt(upload.CopyDocumentID, 10)
                }
                details = append(details, entry)
        }
        return details
}

func (s *Service) SetStarGiftEnabled(ctx context.Context, req SetStarGiftEnabledRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil || req.GiftID <= 0 {
                return CommandResult{}, fmt.Errorf("valid star gift and service are required")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStarGiftEnabled, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"gift_id": strconv.FormatInt(req.GiftID, 10), "enabled": req.Enabled}
                if req.DryRun {
                        return CommandResult{Message: "star gift state change validated", Details: details}, nil
                }
                changed, err := s.gifts.SetCatalogEnabled(ctx, req.GiftID, req.Enabled)
                details["changed"] = changed
                return CommandResult{Message: "star gift state updated", Details: details}, err
        })
}

func (s *Service) SetStarGiftSortOrder(ctx context.Context, req SetStarGiftSortOrderRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil || req.GiftID <= 0 || req.SortOrder < math.MinInt32 || req.SortOrder > math.MaxInt32 {
                return CommandResult{}, fmt.Errorf("valid star gift and service are required")
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStarGiftSortOrder, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"gift_id": strconv.FormatInt(req.GiftID, 10), "sort_order": req.SortOrder}
                if req.DryRun {
                        return CommandResult{Message: "star gift order change validated", Details: details}, nil
                }
                changed, err := s.gifts.SetCatalogSortOrder(ctx, req.GiftID, req.SortOrder)
                details["changed"] = changed
                return CommandResult{Message: "star gift order updated", Details: details}, err
        })
}

func (s *Service) StarGiftAnimation(ctx context.Context, giftID int64) ([]byte, string, bool, error) {
        if s == nil || s.gifts == nil || giftID <= 0 {
                return nil, "", false, nil
        }
        return s.gifts.AnimationMedia(ctx, giftID)
}

// EmojiAnimation returns the Lottie JSON for a custom-emoji document (admin emoji browser preview).
func (s *Service) EmojiAnimation(ctx context.Context, documentID int64) ([]byte, bool, error) {
        if s == nil || s.emoji == nil || documentID <= 0 {
                return nil, false, nil
        }
        return s.emoji.DocumentAnimationJSON(ctx, documentID)
}

func (s *Service) SetStickerSetArchived(ctx context.Context, req SetStickerSetArchivedRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStickerSetArchived, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"set_id": strconv.FormatInt(req.SetID, 10), "archived": req.Archived}
                if req.DryRun {
                        return CommandResult{Message: "sticker set state change validated", Details: details}, nil
                }
                changed, err := s.stickerSets.AdminSetStickerSetArchived(ctx, req.SetID, req.Archived)
                details["changed"] = changed
                return CommandResult{Message: "sticker set state updated", Details: details}, err
        })
}

func (s *Service) SetStickerSetSortOrder(ctx context.Context, req SetStickerSetSortOrderRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 || req.SortOrder < math.MinInt32 || req.SortOrder > math.MaxInt32 {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStickerSetSortOrder, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"set_id": strconv.FormatInt(req.SetID, 10), "sort_order": req.SortOrder}
                if req.DryRun {
                        return CommandResult{Message: "sticker set order change validated", Details: details}, nil
                }
                changed, err := s.stickerSets.AdminSetStickerSetSortOrder(ctx, req.SetID, req.SortOrder)
                details["changed"] = changed
                return CommandResult{Message: "sticker set order updated", Details: details}, err
        })
}

func (s *Service) RenameStickerSet(ctx context.Context, req RenameStickerSetRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 || strings.TrimSpace(req.Title) == "" {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRenameStickerSet, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"set_id": strconv.FormatInt(req.SetID, 10), "title": req.Title}
                if req.DryRun {
                        return CommandResult{Message: "sticker set rename validated", Details: details}, nil
                }
                set, err := s.stickerSets.AdminRenameStickerSet(ctx, req.SetID, req.Title)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["title"] = set.Title
                return CommandResult{Message: "sticker set renamed", Details: details}, nil
        })
}

func (s *Service) DeleteStickerSet(ctx context.Context, req DeleteStickerSetRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeleteStickerSet, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"set_id": strconv.FormatInt(req.SetID, 10)}
                if req.DryRun {
                        return CommandResult{Message: "sticker set deletion validated", Details: details}, nil
                }
                kind, err := s.stickerSets.AdminDeleteStickerSet(ctx, req.SetID)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["kind"] = string(kind)
                return CommandResult{Message: "sticker set deleted", Details: details}, nil
        })
}

func (s *Service) CreateStickerSet(ctx context.Context, req CreateStickerSetRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.ShortName) == "" || strings.TrimSpace(req.Emoji) == "" {
                return CommandResult{}, domain.ErrStickerSetFileInvalid
        }
        mimeType, ok := s.stickerSets.ValidateStickerMaterialUpload(req.FileName, req.Data)
        if !ok {
                return CommandResult{}, domain.ErrStickerSetFileInvalid
        }
        digest := sha256.Sum256(req.Data)
        req.ContentSHA256 = hex.EncodeToString(digest[:])
        kind := domain.StickerSetKindStickers
        if req.Kind == string(domain.StickerSetKindEmoji) {
                kind = domain.StickerSetKindEmoji
        }
        return s.runCommand(ctx, req.CommandMeta, ActionCreateStickerSet, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "title": req.Title, "short_name": req.ShortName, "kind": string(kind),
                        "file_name": req.FileName, "mime_type": mimeType, "bytes": len(req.Data),
                }
                if req.DryRun {
                        return CommandResult{Message: "sticker pack validated", Details: details}, nil
                }
                doc, err := s.stickerSets.AdminUploadStickerMaterial(ctx, req.FileName, req.Data)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                set, _, err := s.stickerSets.AdminCreateStickerSet(ctx, domain.CreateStickerSetRequest{
                        Title:     req.Title,
                        ShortName: req.ShortName,
                        Kind:      kind,
                        Items: []domain.StickerSetItemInput{{
                                DocumentID:         doc.ID,
                                DocumentAccessHash: doc.AccessHash,
                                Emoji:              req.Emoji,
                                Keywords:           req.Keywords,
                        }},
                })
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["set_id"] = strconv.FormatInt(set.ID, 10)
                details["short_name"] = set.ShortName
                return CommandResult{Message: "sticker pack created", Details: details}, nil
        })
}

func (s *Service) AddStickerToSet(ctx context.Context, req AddStickerToSetRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        if strings.TrimSpace(req.Emoji) == "" {
                return CommandResult{}, domain.ErrStickerSetEmojiInvalid
        }
        mimeType, ok := s.stickerSets.ValidateStickerMaterialUpload(req.FileName, req.Data)
        if !ok {
                return CommandResult{}, domain.ErrStickerSetFileInvalid
        }
        digest := sha256.Sum256(req.Data)
        req.ContentSHA256 = hex.EncodeToString(digest[:])
        return s.runCommand(ctx, req.CommandMeta, ActionAddStickerToSet, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{
                        "set_id": strconv.FormatInt(req.SetID, 10), "emoji": req.Emoji,
                        "file_name": req.FileName, "mime_type": mimeType, "bytes": len(req.Data),
                }
                if req.DryRun {
                        return CommandResult{Message: "sticker upload validated", Details: details}, nil
                }
                doc, err := s.stickerSets.AdminUploadStickerMaterial(ctx, req.FileName, req.Data)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                set, _, err := s.stickerSets.AdminAddStickerToSet(ctx, req.SetID, domain.StickerSetItemInput{
                        DocumentID:         doc.ID,
                        DocumentAccessHash: doc.AccessHash,
                        Emoji:              req.Emoji,
                        Keywords:           req.Keywords,
                })
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["document_id"] = strconv.FormatInt(doc.ID, 10)
                details["count"] = set.Count
                return CommandResult{Message: "sticker added", Details: details}, nil
        })
}

func (s *Service) RemoveStickerFromSet(ctx context.Context, req RemoveStickerFromSetRequest) (CommandResult, error) {
        if s == nil || s.stickerSets == nil || req.SetID <= 0 || req.DocumentID <= 0 {
                return CommandResult{}, domain.ErrStickerSetInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionRemoveStickerFromSet, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"set_id": strconv.FormatInt(req.SetID, 10), "document_id": strconv.FormatInt(req.DocumentID, 10)}
                if req.DryRun {
                        return CommandResult{Message: "sticker removal validated", Details: details}, nil
                }
                set, _, err := s.stickerSets.AdminRemoveStickerFromSet(ctx, req.SetID, req.DocumentID)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["count"] = set.Count
                return CommandResult{Message: "sticker removed", Details: details}, nil
        })
}

const maxStickerDocumentBytes = 8 << 20

// StickerDocumentAnimation returns a sticker/custom-emoji document preview for
// the admin console. TGS is decompressed to Lottie JSON; static sticker images
// are returned as-is with a safe image content type.
func (s *Service) StickerDocumentAnimation(ctx context.Context, documentID int64) ([]byte, string, bool, error) {
        if s == nil || s.photos == nil || documentID <= 0 {
                return nil, "", false, nil
        }
        chunk, found, err := s.photos.GetFile(ctx, domain.FileDownloadRequest{
                LocationKey: fmt.Sprintf("doc:%d", documentID),
                Limit:       maxStickerDocumentBytes + 1,
        })
        if err != nil {
                return nil, "", false, err
        }
        if !found || chunk.Total <= 0 || chunk.Total > maxStickerDocumentBytes || int64(len(chunk.Bytes)) != chunk.Total {
                return nil, "", false, nil
        }
        data := chunk.Bytes
        if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
                reader, err := gzip.NewReader(bytes.NewReader(data))
                if err != nil {
                        return nil, "", false, nil
                }
                defer reader.Close()
                decompressed, err := io.ReadAll(io.LimitReader(reader, maxStickerDocumentBytes))
                if err != nil {
                        return nil, "", false, nil
                }
                return decompressed, "application/json; charset=utf-8", true, nil
        }
        detected := http.DetectContentType(data)
        // Видеостикеры (webm) отдаются как есть — консоль рендерит их <video> элементом.
        if !isSafeStickerPreviewImageType(detected) && detected != "video/webm" {
                return nil, "", false, nil
        }
        return data, detected, true, nil
}

func isSafeStickerPreviewImageType(value string) bool {
        switch value {
        case "image/webp", "image/png", "image/jpeg", "image/gif":
                return true
        default:
                return false
        }
}

func (s *Service) GifCatalog(ctx context.Context) ([]domain.GifCatalogEntry, error) {
        if s == nil || s.gifCatalog == nil {
                return nil, domain.ErrGifCatalogUnavailable
        }
        return s.gifCatalog.AdminListGifCatalog(ctx)
}

func (s *Service) CreateGifCatalogEntry(ctx context.Context, req CreateGifCatalogEntryRequest) (CommandResult, error) {
        if s == nil || s.gifCatalog == nil {
                return CommandResult{}, domain.ErrGifCatalogUnavailable
        }
        if strings.TrimSpace(req.Title) == "" {
                return CommandResult{}, domain.ErrGifCatalogEntryInvalid
        }
        mimeType, ok := s.gifCatalog.ValidateGifUpload(req.FileName, req.Data)
        if !ok {
                return CommandResult{}, domain.ErrGifCatalogFileInvalid
        }
        digest := sha256.Sum256(req.Data)
        req.ContentSHA256 = hex.EncodeToString(digest[:])
        return s.runCommand(ctx, req.CommandMeta, ActionCreateGifCatalogEntry, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"title": req.Title, "file_name": req.FileName, "mime_type": mimeType, "bytes": len(req.Data)}
                entries, err := s.gifCatalog.AdminListGifCatalog(ctx)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                if len(entries) >= domain.MaxGifCatalogEntries {
                        return CommandResult{Details: details}, domain.ErrGifCatalogFull
                }
                if req.DryRun {
                        return CommandResult{Message: "gif catalog entry validated", Details: details}, nil
                }
                doc, err := s.gifCatalog.AdminUploadGifMaterial(ctx, req.FileName, req.Data)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                entry, err := s.gifCatalog.AdminCreateGifCatalogEntry(ctx, req.Title, doc.ID)
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["id"], details["document_id"] = strconv.FormatInt(entry.ID, 10), strconv.FormatInt(doc.ID, 10)
                return CommandResult{Message: "gif catalog entry created", Details: details}, nil
        })
}

func (s *Service) SetGifCatalogEnabled(ctx context.Context, req SetGifCatalogEnabledRequest) (CommandResult, error) {
        if s == nil || s.gifCatalog == nil || req.ID <= 0 {
                return CommandResult{}, domain.ErrGifCatalogEntryInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetGifCatalogEnabled, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"id": strconv.FormatInt(req.ID, 10), "enabled": req.Enabled}
                if req.DryRun {
                        return CommandResult{Message: "gif catalog state validated", Details: details}, nil
                }
                changed, err := s.gifCatalog.AdminSetGifCatalogEnabled(ctx, req.ID, req.Enabled)
                details["changed"] = changed
                return CommandResult{Message: "gif catalog state updated", Details: details}, err
        })
}

func (s *Service) SetGifCatalogSortOrder(ctx context.Context, req SetGifCatalogSortOrderRequest) (CommandResult, error) {
        if s == nil || s.gifCatalog == nil || req.ID <= 0 {
                return CommandResult{}, domain.ErrGifCatalogEntryInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetGifCatalogSortOrder, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"id": strconv.FormatInt(req.ID, 10), "sort_order": req.SortOrder}
                if req.DryRun {
                        return CommandResult{Message: "gif catalog order validated", Details: details}, nil
                }
                changed, err := s.gifCatalog.AdminSetGifCatalogSortOrder(ctx, req.ID, req.SortOrder)
                details["changed"] = changed
                return CommandResult{Message: "gif catalog order updated", Details: details}, err
        })
}

func (s *Service) DeleteGifCatalogEntry(ctx context.Context, req DeleteGifCatalogEntryRequest) (CommandResult, error) {
        if s == nil || s.gifCatalog == nil || req.ID <= 0 {
                return CommandResult{}, domain.ErrGifCatalogEntryInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionDeleteGifCatalogEntry, 0, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"id": strconv.FormatInt(req.ID, 10)}
                if req.DryRun {
                        return CommandResult{Message: "gif catalog deletion validated", Details: details}, nil
                }
                changed, err := s.gifCatalog.AdminDeleteGifCatalogEntry(ctx, req.ID)
                details["changed"] = changed
                return CommandResult{Message: "gif catalog entry deleted", Details: details}, err
        })
}

func (s *Service) GifCatalogDocumentPreview(ctx context.Context, documentID int64) ([]byte, string, bool, error) {
        if s == nil || s.gifCatalog == nil || documentID <= 0 {
                return nil, "", false, nil
        }
        chunk, found, err := s.gifCatalog.GetFile(ctx, domain.FileDownloadRequest{LocationKey: fmt.Sprintf("doc:%d", documentID), Limit: domain.MaxGifCatalogDocumentSize + 1})
        if err != nil || !found {
                return nil, "", found, err
        }
        if chunk.Total <= 0 || chunk.Total > domain.MaxGifCatalogDocumentSize || int64(len(chunk.Bytes)) != chunk.Total {
                return nil, "", false, nil
        }
        detected := http.DetectContentType(chunk.Bytes)
        if detected != "video/mp4" && !strings.HasPrefix(detected, "video/") {
                return nil, "", false, nil
        }
        return chunk.Bytes, detected, true, nil
}

func (s *Service) AccountAvatar(ctx context.Context, userID int64) ([]byte, string, bool, error) {
        if s == nil || s.photos == nil || userID <= 0 {
                return nil, "", false, nil
        }
        photo, found, err := s.photos.CurrentProfilePhotoKind(ctx, domain.PeerTypeUser, userID, domain.ProfilePhotoKindProfile)
        if err != nil || !found {
                return nil, "", found, err
        }
        return s.avatarBytes(ctx, photo)
}

func (s *Service) ChannelAvatar(ctx context.Context, channelID int64) ([]byte, string, bool, error) {
        if s == nil || s.photos == nil || s.channels == nil || channelID <= 0 {
                return nil, "", false, nil
        }
        channel, err := s.channels.GetChannelByID(ctx, channelID)
        if err != nil {
                return nil, "", false, err
        }
        if channel.PhotoID == 0 {
                return nil, "", false, nil
        }
        photo, found, err := s.photos.GetPhoto(ctx, channel.PhotoID)
        if err != nil || !found {
                return nil, "", found, err
        }
        return s.avatarBytes(ctx, photo)
}

func (s *Service) avatarBytes(ctx context.Context, photo domain.Photo) ([]byte, string, bool, error) {
        size, inline, ok := bestAccountPhotoSize(photo.Sizes)
        if !ok {
                return nil, "", false, nil
        }
        data := inline
        if len(data) == 0 {
                chunk, found, err := s.photos.GetFile(ctx, domain.FileDownloadRequest{
                        LocationKey: fmt.Sprintf("photo:%d:%s", photo.ID, size.Type),
                        Limit:       MaxAccountAvatarBytes + 1,
                })
                if err != nil || !found {
                        return nil, "", found, err
                }
                if chunk.Total <= 0 || chunk.Total > MaxAccountAvatarBytes || int64(len(chunk.Bytes)) != chunk.Total {
                        return nil, "", false, nil
                }
                data = chunk.Bytes
        }
        if len(data) == 0 || len(data) > MaxAccountAvatarBytes {
                return nil, "", false, nil
        }
        mimeType := http.DetectContentType(data)
        if !safeAccountImageType(mimeType) {
                return nil, "", false, nil
        }
        return data, mimeType, true, nil
}

func bestAccountPhotoSize(sizes []domain.PhotoSize) (domain.PhotoSize, []byte, bool) {
        var best domain.PhotoSize
        var bestBytes []byte
        bestScore := int64(-1)
        for _, size := range sizes {
                if !validAccountPhotoSizeType(size.Type) {
                        continue
                }
                var inline []byte
                switch size.Kind {
                case domain.PhotoSizeKindCached:
                        if len(size.Bytes) == 0 || len(size.Bytes) > MaxAccountAvatarBytes {
                                continue
                        }
                        inline = size.Bytes
                case domain.PhotoSizeKindDefault, domain.PhotoSizeKindProgressive:
                default:
                        continue
                }
                score := int64(size.W) * int64(size.H)
                if score <= 0 {
                        score = int64(size.Size)
                }
                if score > bestScore {
                        best, bestBytes, bestScore = size, inline, score
                }
        }
        return best, bestBytes, bestScore >= 0
}

func validAccountPhotoSizeType(value string) bool {
        if value == "" || len(value) > 8 {
                return false
        }
        for _, r := range value {
                if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
                        continue
                }
                return false
        }
        return true
}

func safeAccountImageType(value string) bool {
        switch value {
        case "image/jpeg", "image/png", "image/gif", "image/webp":
                return true
        default:
                return false
        }
}

func (s *Service) StarGiftCollectibles(ctx context.Context, giftID int64) (domain.StarGiftUpgradePreview, bool, error) {
        if s == nil || s.gifts == nil || giftID <= 0 {
                return domain.StarGiftUpgradePreview{}, false, nil
        }
        return s.gifts.CollectiblePreview(ctx, giftID)
}

// StarGiftCollectibleRevision (раунд 32) читает ЛЮБУЮ ревизию коллекции по id —
// источник копирования моделей/узоров/фонов для новой ревизии («правка»
// существующей ревизии или перенос пула с другого подарка).
func (s *Service) StarGiftCollectibleRevision(ctx context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error) {
        if s == nil || s.gifts == nil || revisionID <= 0 {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        return s.gifts.CollectibleRevision(ctx, revisionID)
}

// StarGiftCollectibleRevisionSummaries (раунд 34/36) — список ревизий коллекции
// в лёгкой проекции: выбор источника копирования атрибутов блоками
// (модели/фоны/узоры) в админке без загрузки полных метаданных. Непустой slug
// отбирает ревизии по slug_prefix И gift_id (slug мог смениться между
// публикациями); пустые выборки замещаются последними ревизиями всех
// коллекций (scope "all"), чтобы выбор источника оставался доступным.
func (s *Service) StarGiftCollectibleRevisionSummaries(ctx context.Context, giftID int64, slug string) ([]domain.StarGiftCollectibleRevisionSummary, string, error) {
        if s == nil || s.gifts == nil || giftID <= 0 {
                return nil, "", domain.ErrStarGiftCollectibleInvalid
        }
        return s.gifts.CollectibleRevisionSummaries(ctx, giftID, slug)
}

// SetStarGiftCollectibleSupply (раунд 34) — правит лимит возможных улучшенных
// подарков (supply_total) опубликованной ревизии коллекции. Ревизия неизменяема
// по атрибутам; лимит только повышается (ниже issued — отказ), issued/slug не
// трогаются.
func (s *Service) SetStarGiftCollectibleSupply(ctx context.Context, req SetStarGiftCollectibleSupplyRequest) (CommandResult, error) {
        if s == nil || s.gifts == nil {
                return CommandResult{}, fmt.Errorf("star gift service is not configured")
        }
        if req.GiftID <= 0 || req.SupplyTotal <= 0 {
                return CommandResult{}, domain.ErrStarGiftCollectibleInvalid
        }
        return s.runCommand(ctx, req.CommandMeta, ActionSetStarGiftCollectibleSupply, req.GiftID, domain.Peer{}, req, func() (CommandResult, error) {
                details := map[string]any{"gift_id": strconv.FormatInt(req.GiftID, 10), "supply_total": req.SupplyTotal}
                if req.DryRun {
                        return CommandResult{Message: "collectible supply validated", Details: details}, nil
                }
                revision, err := s.gifts.SetCollectibleSupplyTotal(ctx, domain.StarGiftCollectibleSupplyWrite{
                        GiftID: req.GiftID, SupplyTotal: req.SupplyTotal, Actor: req.Actor, CommandID: req.CommandID,
                })
                if err != nil {
                        return CommandResult{Details: details}, err
                }
                details["revision_id"] = strconv.FormatInt(revision.ID, 10)
                details["revision"] = revision.Revision
                details["issued"] = revision.Issued
                details["supply_total"] = revision.SupplyTotal
                return CommandResult{Message: "collectible supply updated", Details: details}, nil
        })
}

func (s *Service) StarGiftCollectibleAnimation(ctx context.Context, giftID int64, kind domain.StarGiftCollectibleAttributeKind, attributeID int64) ([]byte, bool, error) {
        if s == nil || s.gifts == nil || giftID <= 0 || attributeID <= 0 {
                return nil, false, nil
        }
        if kind != domain.StarGiftCollectibleModel && kind != domain.StarGiftCollectiblePattern {
                return nil, false, domain.ErrStarGiftCollectibleInvalid
        }
        return s.gifts.CollectibleAnimationJSON(ctx, giftID, kind, attributeID)
}

func (s *Service) runCommand(ctx context.Context, meta CommandMeta, action string, targetUserID int64, targetPeer domain.Peer, request any, fn func() (CommandResult, error)) (CommandResult, error) {
        if s == nil || s.commands == nil {
                return CommandResult{}, fmt.Errorf("admin command store is not configured")
        }
        meta.CommandID = strings.TrimSpace(meta.CommandID)
        meta.Actor = strings.TrimSpace(meta.Actor)
        meta.Reason = strings.TrimSpace(meta.Reason)
        if meta.CommandID == "" || len(meta.CommandID) > maxCommandIDLength {
                return CommandResult{}, fmt.Errorf("command_id is required and must be <= %d bytes", maxCommandIDLength)
        }
        if meta.Actor == "" || len(meta.Actor) > maxActorLength {
                return CommandResult{}, fmt.Errorf("actor is required and must be <= %d bytes", maxActorLength)
        }
        if meta.Reason == "" || len(meta.Reason) > maxReasonLength {
                return CommandResult{}, fmt.Errorf("reason is required and must be <= %d bytes", maxReasonLength)
        }
        requestJSON, err := json.Marshal(request)
        if err != nil {
                return CommandResult{}, fmt.Errorf("marshal admin request: %w", err)
        }
        cmd, created, err := s.commands.BeginCommand(ctx, domain.AdminCommand{
                CommandID:    meta.CommandID,
                Actor:        meta.Actor,
                Action:       action,
                TargetUserID: targetUserID,
                TargetPeer:   targetPeer,
                DryRun:       meta.DryRun,
                Reason:       meta.Reason,
                RequestJSON:  requestJSON,
                Status:       domain.AdminCommandRunning,
                CreatedAt:    s.now(),
        })
        if err != nil {
                return CommandResult{}, err
        }
        if !created {
                if cmd.Action != action || cmd.DryRun != meta.DryRun || !sameJSON(cmd.RequestJSON, requestJSON) {
                        return CommandResult{CommandID: meta.CommandID, Action: action, Status: string(domain.AdminCommandFailed), Error: "COMMAND_ID_CONFLICT", Message: "command_id is already bound to a different request"}, fmt.Errorf("COMMAND_ID_CONFLICT")
                }
                return resultFromCommand(cmd), nil
        }
        result, opErr := fn()
        result.CommandID = meta.CommandID
        result.Action = action
        result.DryRun = meta.DryRun
        result.TargetUserID = targetUserID
        result.TargetPeer = targetPeer
        status := domain.AdminCommandCompleted
        if opErr != nil {
                status = domain.AdminCommandFailed
                result.Status = string(status)
                result.Error = opErr.Error()
                if result.Message == "" {
                        result.Message = "command failed"
                }
        } else {
                result.Status = string(status)
        }
        resultJSON, marshalErr := json.Marshal(result)
        if marshalErr != nil {
                return result, fmt.Errorf("marshal admin result: %w", marshalErr)
        }
        response := result
        if len(result.transientDetails) > 0 {
                response.Details = make(map[string]any, len(result.Details)+len(result.transientDetails))
                for key, value := range result.Details {
                        response.Details[key] = value
                }
                for key, value := range result.transientDetails {
                        response.Details[key] = value
                }
        }
        errorText := ""
        if opErr != nil {
                errorText = opErr.Error()
        }
        if _, err := s.commands.FinishCommand(ctx, meta.CommandID, status, resultJSON, errorText); err != nil {
                return response, err
        }
        return response, opErr
}

func sameJSON(a, b []byte) bool {
        var left, right any
        if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
                return string(a) == string(b)
        }
        return reflect.DeepEqual(left, right)
}

func resultFromCommand(cmd domain.AdminCommand) CommandResult {
        var result CommandResult
        if len(cmd.ResultJSON) > 0 {
                if err := json.Unmarshal(cmd.ResultJSON, &result); err == nil {
                        result.AlreadyExecuted = true
                        return result
                }
        }
        result = CommandResult{
                CommandID:       cmd.CommandID,
                Action:          cmd.Action,
                Status:          string(cmd.Status),
                AlreadyExecuted: true,
                DryRun:          cmd.DryRun,
                TargetUserID:    cmd.TargetUserID,
                TargetPeer:      cmd.TargetPeer,
                Message:         "command already exists",
                Error:           cmd.Error,
        }
        return result
}

func (s *Service) notifyUserChanged(ctx context.Context, u domain.User) error {
        if s == nil || s.userNotifier == nil {
                return nil
        }
        return s.userNotifier.NotifyUserChanged(ctx, u)
}

func (s *Service) notifyUserModerationFlagsChanged(ctx context.Context, u domain.User) error {
        if s == nil || s.userModerationNotifier == nil {
                return s.notifyUserChanged(ctx, u)
        }
        return s.userModerationNotifier.NotifyUserModerationFlagsChanged(ctx, u)
}

func (s *Service) notifyAccountFreezeChanged(ctx context.Context, freeze domain.AccountFreeze) error {
        if s == nil || s.freezeNotifier == nil {
                return nil
        }
        return s.freezeNotifier.NotifyAccountFreezeChanged(ctx, freeze)
}

func (s *Service) notifyStarsBalanceChanged(ctx context.Context, balance domain.StarsBalance) error {
        if s == nil || s.starsNotifier == nil {
                return nil
        }
        return s.starsNotifier.NotifyStarsBalanceChanged(ctx, balance)
}

func (s *Service) notifyChannelChanged(ctx context.Context, ch domain.Channel) error {
        if s == nil || s.channelNotifier == nil {
                return nil
        }
        return s.channelNotifier.NotifyChannelChanged(ctx, ch)
}

func premiumCommandDetails(u domain.User, months int, now time.Time) map[string]any {
        active := u.PremiumActiveAt(now.Unix())
        base := now
        if active {
                base = time.Unix(int64(u.PremiumUntil), 0)
        }
        projected := 0
        if months > 0 {
                projected = int(base.AddDate(0, months, 0).Unix())
        }
        return map[string]any{
                "previous_premium_until":  u.PremiumUntil,
                "previous_premium_active": active,
                "months":                  months,
                "new_premium_until":       projected,
                "would_change":            months > 0 || u.PremiumUntil != 0,
        }
}

// premiumAdminActorID gives the entitlement/audit tables a stable positive
// identity for an operator name without pretending that the operator is a
// Telegram user.
func premiumAdminActorID(actor string) int64 {
        h := fnv.New64a()
        _, _ = h.Write([]byte(strings.TrimSpace(actor)))
        id := int64(h.Sum64() & 0x7fffffffffffffff)
        if id == 0 {
                return 1
        }
        return id
}

func revokeTargets(items []domain.Authorization, req RevokeSessionsRequest) ([]domain.Authorization, domain.Authorization, error) {
        if req.Hash != 0 {
                for _, a := range items {
                        if a.Hash == req.Hash {
                                return []domain.Authorization{a}, domain.Authorization{}, nil
                        }
                }
                return nil, domain.Authorization{}, nil
        }
        var keep domain.Authorization
        if req.KeepHash != 0 {
                found := false
                for _, a := range items {
                        if a.Hash == req.KeepHash {
                                keep = a
                                found = true
                                break
                        }
                }
                if !found {
                        return nil, domain.Authorization{}, fmt.Errorf("keep_hash authorization not found")
                }
        }
        targets := make([]domain.Authorization, 0, len(items))
        for _, a := range items {
                if req.KeepHash != 0 && a.Hash == req.KeepHash {
                        continue
                }
                targets = append(targets, a)
        }
        return targets, keep, nil
}

func authorizationHashes(items []domain.Authorization) []int64 {
        out := make([]int64, 0, len(items))
        for _, a := range items {
                out = append(out, a.Hash)
        }
        sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
        return out
}

func normalizeIDs(ids []int) ([]int, error) {
        if len(ids) == 0 {
                return nil, domain.ErrMessageIDInvalid
        }
        if len(ids) > domain.MaxDeleteMessageIDs {
                return nil, fmt.Errorf("too many ids: %d > %d", len(ids), domain.MaxDeleteMessageIDs)
        }
        seen := make(map[int]struct{}, len(ids))
        out := make([]int, 0, len(ids))
        for _, id := range ids {
                if id <= 0 || id > domain.MaxMessageBoxID {
                        return nil, domain.ErrMessageIDInvalid
                }
                if _, ok := seen[id]; ok {
                        continue
                }
                seen[id] = struct{}{}
                out = append(out, id)
        }
        sort.Ints(out)
        return out, nil
}

func validatePrivateMessageSelection(ownerUserID int64, peer domain.Peer, ids []int, messages []domain.Message) ([]int, []int, error) {
        foundSet := make(map[int]domain.Message, len(messages))
        for _, msg := range messages {
                foundSet[msg.ID] = msg
                if msg.OwnerUserID != ownerUserID || msg.Peer.Type != domain.PeerTypeUser || msg.Peer.ID != peer.ID {
                        return nil, nil, domain.ErrMessageIDInvalid
                }
        }
        found := make([]int, 0, len(messages))
        missing := make([]int, 0)
        for _, id := range ids {
                if _, ok := foundSet[id]; ok {
                        found = append(found, id)
                        continue
                }
                missing = append(missing, id)
        }
        return found, missing, nil
}

func summarizeDeleteResult(res domain.DeleteMessagesResult) []any {
        out := make([]any, 0, len(res.Deleted))
        for _, item := range res.Deleted {
                ids := append([]int(nil), item.MessageIDs...)
                sort.Ints(ids)
                pts, ptsCount := item.AffectedPts()
                out = append(out, map[string]any{
                        "user_id":     item.UserID,
                        "message_ids": ids,
                        "pts":         pts,
                        "pts_count":   ptsCount,
                })
        }
        return out
}

func messageIDs(messages []domain.Message) []int {
        out := make([]int, 0, len(messages))
        for _, msg := range messages {
                out = append(out, msg.ID)
        }
        return out
}
