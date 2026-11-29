// Package stargifts implements the durable Star Gift catalog and received-gift state.
package stargifts

import (
        "bytes"
        "context"
        "crypto/rand"
        "encoding/base64"
        "encoding/binary"
        "encoding/json"
        "fmt"
        "strings"
        "sync"
        "time"

        "telesrv/internal/branding"
        "telesrv/internal/domain"
        "telesrv/internal/store"
)

// BlobBackend is the content-addressed media boundary used by the catalog importer.
type BlobBackend interface {
        Name() string
        Put(ctx context.Context, data []byte) (string, error)
        Get(ctx context.Context, objectKey string) ([]byte, error)
}

type Service struct {
        store      store.StarGiftStore
        upgrades   store.StarGiftUpgradeStore
        lifecycle  store.StarGiftLifecycleStore
        withdrawal StarGiftWithdrawalProvider
        blobs      BlobBackend
        dc         int

        mu    sync.RWMutex
        built bool
        gifts []domain.StarGift
        byID  map[int64]domain.StarGift
        hash  int

        formMu sync.Mutex
        forms  map[starGiftPurchaseFormKey]domain.StarGiftPurchaseForm
}

type starGiftPurchaseFormKey struct {
        buyerUserID int64
        formID      int64
}

// AtomicPurchaseConfigured reports whether the production aggregate
// coordinator is installed. It lets the RPC package keep its isolated memory
// test adapter without silently downgrading PostgreSQL deployments.
func (s *Service) AtomicPurchaseConfigured() bool { return s != nil && s.lifecycle != nil }

type Option func(*Service)

func WithUpgradeStore(upgrades store.StarGiftUpgradeStore) Option {
        return func(service *Service) { service.upgrades = upgrades }
}

func WithLifecycleStore(lifecycle store.StarGiftLifecycleStore) Option {
        return func(service *Service) { service.lifecycle = lifecycle }
}

type StarGiftWithdrawalProvider interface {
        Name() string
        CreateWithdrawal(ctx context.Context, req StarGiftWithdrawalProviderRequest) (StarGiftWithdrawalProviderResult, error)
}

type StarGiftWithdrawalProviderRequest struct {
        UserID int64
        Gift   domain.UniqueStarGift
}

type StarGiftWithdrawalProviderResult struct {
        RequestID string
        URL       string
        ExpiresAt int
}

func WithWithdrawalProvider(provider StarGiftWithdrawalProvider) Option {
        return func(service *Service) { service.withdrawal = provider }
}

func NewService(st store.StarGiftStore, blobs BlobBackend, dc int, opts ...Option) *Service {
        service := &Service{store: st, blobs: blobs, dc: dc, forms: make(map[starGiftPurchaseFormKey]domain.StarGiftPurchaseForm)}
        for _, opt := range opts {
                opt(service)
        }
        return service
}

func (s *Service) ensureCatalog(ctx context.Context) error {
        s.mu.RLock()
        built := s.built
        s.mu.RUnlock()
        if built {
                return nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        if s.built {
                return nil
        }
        if s.store == nil {
                return fmt.Errorf("star gift store is not configured")
        }
        gifts, err := s.store.Catalog(ctx)
        if err != nil {
                return err
        }
        s.gifts = gifts
        s.byID = make(map[int64]domain.StarGift, len(gifts))
        for _, gift := range gifts {
                s.byID[gift.ID] = gift
        }
        s.hash = domain.StarGiftCatalogHash(gifts)
        s.built = true
        return nil
}

func (s *Service) Catalog(ctx context.Context) ([]domain.StarGift, error) {
        if err := s.ensureCatalog(ctx); err != nil {
                return nil, err
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        return append([]domain.StarGift(nil), s.gifts...), nil
}

// UserPurchaseCounts делегирует в хранилище число уже отправленных пользователем
// экземпляров подарков (star_gift_user_purchases). Персональный остаток
// per_user_remains считается в rpc-слое; хранилища без персистентных покупок
// (in-memory) отдают пустую карту — счётчик просто не убывает.
func (s *Service) UserPurchaseCounts(ctx context.Context, userID int64, giftIDs []int64) (map[int64]int, error) {
        if s == nil || s.store == nil {
                return map[int64]int{}, nil
        }
        if src, ok := s.store.(interface {
                UserPurchaseCounts(ctx context.Context, userID int64, giftIDs []int64) (map[int64]int, error)
        }); ok {
                return src.UserPurchaseCounts(ctx, userID, giftIDs)
        }
        return map[int64]int{}, nil
}

func (s *Service) CatalogHash(ctx context.Context) (int, error) {
        if err := s.ensureCatalog(ctx); err != nil {
                return 0, err
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        return s.hash, nil
}

func (s *Service) GiftByID(ctx context.Context, id int64) (domain.StarGift, bool, error) {
        if err := s.ensureCatalog(ctx); err != nil {
                return domain.StarGift{}, false, err
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        gift, ok := s.byID[id]
        return gift, ok, nil
}

func (s *Service) GiftRevisionByID(ctx context.Context, revisionID int64) (domain.StarGift, bool, error) {
        if s == nil || s.store == nil {
                return domain.StarGift{}, false, nil
        }
        return s.store.CatalogRevision(ctx, revisionID)
}

// InvalidateStarGiftCatalog implements the shared PostgreSQL read-model listener boundary.
func (s *Service) InvalidateStarGiftCatalog() {
        if s == nil {
                return
        }
        s.mu.Lock()
        s.built = false
        s.gifts = nil
        s.byID = nil
        s.hash = 0
        s.mu.Unlock()
}

func (s *Service) FlushStarGiftCatalog() { s.InvalidateStarGiftCatalog() }

func (s *Service) CreateCatalogRevision(ctx context.Context, write domain.StarGiftCatalogWrite) (domain.StarGiftCatalogEntry, error) {
        if s == nil || s.store == nil || s.blobs == nil {
                return domain.StarGiftCatalogEntry{}, fmt.Errorf("star gift catalog importer is not configured")
        }
        write.Title = branding.UserVisibleText(strings.TrimSpace(write.Title), "")
        if write.Stars <= 0 || write.ConvertStars < 0 || write.ConvertStars > write.Stars ||
                !validStarGiftAnimationDimensions(write.Animation) || len(write.Animation.TGS) == 0 ||
                len([]rune(write.Title)) > domain.MaxStarGiftTitleRunes {
                return domain.StarGiftCatalogEntry{}, domain.ErrStarGiftInvalid
        }
        if err := s.materializeCatalogWrite(ctx, &write); err != nil {
                return domain.StarGiftCatalogEntry{}, err
        }
        entry, err := s.store.CreateCatalogRevision(ctx, write)
        if err != nil {
                return domain.StarGiftCatalogEntry{}, err
        }
        s.InvalidateStarGiftCatalog()
        return entry, nil
}

func (s *Service) materializeCatalogWrite(ctx context.Context, write *domain.StarGiftCatalogWrite) error {
        objectKey, err := s.blobs.Put(ctx, write.Animation.TGS)
        if err != nil {
                return fmt.Errorf("store star gift animation: %w", err)
        }
        documentID, err := randomPositiveInt64()
        if err != nil {
                return err
        }
        accessHash, err := randomPositiveInt64()
        if err != nil {
                return err
        }
        fileReference := make([]byte, 16)
        if _, err := rand.Read(fileReference); err != nil {
                return fmt.Errorf("generate star gift file reference: %w", err)
        }
        // Раунд 42: MIME/имя файла/атрибуты зависят от формата. Медиа-ревизии
        // (.webp/.webm/.png) отдаются клиентам как есть — официальный клиент
        // рендерит sticker-документ по его mime (image/webp, video/webm,
        // image/png); store-гейт CreateCatalogRevision сверяет mime документа с
        // mime формата, поэтому каноничный tgsticker на медиа-ревизии давал
        // «stargift: invalid gift id» уже после успешной проверки файла.
        mimeType := write.Animation.SourceFormat.MimeType()
        fileName := write.Animation.SourceFormat.FileName()
        attributes := []domain.DocumentAttribute{
                {Kind: domain.DocAttrImageSize, W: write.Animation.Width, H: write.Animation.Height},
                {Kind: domain.DocAttrSticker, Alt: "🎁"},
                {Kind: domain.DocAttrFilename, FileName: fileName},
        }
        if write.Animation.SourceFormat == domain.StarGiftAnimationWEBM && write.Animation.OutPoint > 0 {
                // video/webm-стикеры несут атрибут Video с размерами и длительностью
                // (секунды), как у видео-стикеров, загружаемых клиентами.
                attributes = append(attributes, domain.DocumentAttribute{
                        Kind: domain.DocAttrVideo, W: write.Animation.Width, H: write.Animation.Height,
                        Duration: write.Animation.OutPoint,
                })
        }
        write.Document = domain.Document{
                ID:            documentID,
                AccessHash:    accessHash,
                FileReference: fileReference,
                Date:          int(time.Now().Unix()),
                MimeType:      mimeType,
                Size:          int64(len(write.Animation.TGS)),
                DCID:          s.dc,
                Attributes:    attributes,
        }
        write.Blob = domain.FileBlob{
                LocationKey: fmt.Sprintf("doc:%d", documentID),
                Backend:     domain.MediaBackend(s.blobs.Name()),
                ObjectKey:   objectKey,
                Size:        int64(len(write.Animation.TGS)),
                SHA256:      append([]byte(nil), write.Animation.SHA256...),
                MimeType:    mimeType,
        }
        return nil
}

// materializeAnimationAsset materializes one verified animation into a blob +
// sticker document pair (per-format MIME/filename/attributes). Shared by the
// catalog import (CreateCatalogRevision) and the settings editor
// (UpdateCatalogSettings, раунд 34: замена анимации в окне редактирования).
// Без материализации store-гейт newAnimation (Document/Blob != nil) никогда
// не срабатывал и загруженный файл молча отбрасывался — «Изменение анимации
// не работает, хоть файлы и проходят проверку».
func (s *Service) materializeAnimationAsset(ctx context.Context, animation domain.StarGiftAnimation) (domain.Document, domain.FileBlob, error) {
        if animation.SourceFormat.IsLottieFamily() {
                if animation.Width != 512 || animation.Height != 512 || len(animation.TGS) == 0 {
                        return domain.Document{}, domain.FileBlob{}, domain.ErrStarGiftInvalid
                }
        } else if animation.Width <= 0 || animation.Height <= 0 ||
                animation.Width > 512 || animation.Height > 512 || len(animation.TGS) == 0 {
                return domain.Document{}, domain.FileBlob{}, domain.ErrStarGiftInvalid
        }
        write := domain.StarGiftCatalogWrite{Animation: animation}
        if err := s.materializeCatalogWrite(ctx, &write); err != nil {
                return domain.Document{}, domain.FileBlob{}, err
        }
        return write.Document, write.Blob, nil
}

// validStarGiftAnimationDimensions — габариты ревизии каталога: Lottie/TGS
// обязаны быть ровно 512×512 (shape-check нормализации), медиа-форматы — в
// пределах стикер-лимита 512×512 (не обязательно квадратные).
func validStarGiftAnimationDimensions(animation domain.StarGiftAnimation) bool {
        if animation.SourceFormat.IsLottieFamily() {
                return animation.Width == 512 && animation.Height == 512
        }
        return animation.Width > 0 && animation.Height > 0 &&
                animation.Width <= 512 && animation.Height <= 512
}

// CreateCatalogBundle materializes every verified asset before publishing both active
// revision pointers in one store transaction. Blob writes are content-addressed and may be
// safely orphaned for later GC if the database transaction fails.
func (s *Service) CreateCatalogBundle(ctx context.Context, write domain.StarGiftCatalogBundleWrite) (domain.StarGiftCatalogBundleResult, error) {
        if s == nil || s.store == nil || s.blobs == nil {
                return domain.StarGiftCatalogBundleResult{}, fmt.Errorf("star gift catalog importer is not configured")
        }
        write.Catalog.Title = branding.UserVisibleText(strings.TrimSpace(write.Catalog.Title), "")
        write.Catalog.AuctionSlug = branding.UserVisibleText(strings.TrimSpace(write.Catalog.AuctionSlug), "")
        if write.Catalog.Stars <= 0 || write.Catalog.ConvertStars < 0 || write.Catalog.ConvertStars > write.Catalog.Stars ||
                !validStarGiftAnimationDimensions(write.Catalog.Animation) || len(write.Catalog.Animation.TGS) == 0 ||
                len([]rune(write.Catalog.Title)) > domain.MaxStarGiftTitleRunes {
                return domain.StarGiftCatalogBundleResult{}, domain.ErrStarGiftInvalid
        }
        var officialSource map[string]any
        if write.Catalog.OfficialGiftID < 0 {
                return domain.StarGiftCatalogBundleResult{}, domain.ErrStarGiftInvalid
        }
        if write.Catalog.OfficialGiftID > 0 && (len(write.Catalog.SourceManifestSHA256) != 32 ||
                json.Unmarshal(write.Catalog.OfficialSourceJSON, &officialSource) != nil || officialSource == nil) {
                return domain.StarGiftCatalogBundleResult{}, domain.ErrStarGiftInvalid
        }
        if write.Catalog.OfficialGiftID == 0 && (len(write.Catalog.SourceManifestSHA256) != 0 || len(write.Catalog.OfficialSourceJSON) != 0) {
                return domain.StarGiftCatalogBundleResult{}, domain.ErrStarGiftInvalid
        }
        if write.Collectible != nil {
                write.Collectible.SlugPrefix = strings.ToLower(strings.TrimSpace(write.Collectible.SlugPrefix))
                brandCollectibleAttributes(write.Collectible.Models)
                brandCollectibleAttributes(write.Collectible.Patterns)
                brandCollectibleAttributes(write.Collectible.Backdrops)
                if write.Collectible.OfficialGiftID != write.Catalog.OfficialGiftID ||
                        !bytes.Equal(write.Collectible.SourceManifestSHA256, write.Catalog.SourceManifestSHA256) {
                        return domain.StarGiftCatalogBundleResult{}, domain.ErrStarGiftCollectibleInvalid
                }
                validation := *write.Collectible
                if validation.GiftID == 0 {
                        validation.GiftID = write.Catalog.GiftID
                        if validation.GiftID == 0 {
                                validation.GiftID = 1
                        }
                }
                if err := domain.ValidateStarGiftCollectibleDraft(validation); err != nil {
                        return domain.StarGiftCatalogBundleResult{}, err
                }
        }
        if err := s.materializeCatalogWrite(ctx, &write.Catalog); err != nil {
                return domain.StarGiftCatalogBundleResult{}, err
        }
        if write.Collectible != nil {
                if err := s.materializeCollectibleAttributes(ctx, write.Collectible.Models); err != nil {
                        return domain.StarGiftCatalogBundleResult{}, err
                }
                if err := s.materializeCollectibleAttributes(ctx, write.Collectible.Patterns); err != nil {
                        return domain.StarGiftCatalogBundleResult{}, err
                }
        }
        result, err := s.store.CreateCatalogBundle(ctx, write)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func (s *Service) SetCatalogEnabled(ctx context.Context, giftID int64, enabled bool) (bool, error) {
        changed, err := s.store.SetCatalogEnabled(ctx, giftID, enabled)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return changed, err
}

func (s *Service) SetCatalogSortOrder(ctx context.Context, giftID int64, sortOrder int) (bool, error) {
        changed, err := s.store.SetCatalogSortOrder(ctx, giftID, sortOrder)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return changed, err
}

func (s *Service) AnimationJSON(ctx context.Context, giftID int64) ([]byte, bool, error) {
        return s.store.AnimationJSON(ctx, giftID)
}

func (s *Service) PublishCollectibleRevision(ctx context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error) {
        if s == nil || s.store == nil {
                return domain.StarGiftCollectibleRevision{}, fmt.Errorf("star gift collectible store is not configured")
        }
        brandCollectibleAttributes(write.Models)
        brandCollectibleAttributes(write.Patterns)
        brandCollectibleAttributes(write.Backdrops)
        revision, err := s.store.PublishCollectibleRevision(ctx, write)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return revision, err
}

// CreateCollectibleRevision materializes the normalized model/pattern animations and then
// atomically publishes the complete immutable attribute pool. Callers must pass animations
// produced by PrepareAnimation; partial revisions are never exposed to clients.
func (s *Service) CreateCollectibleRevision(ctx context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error) {
        if s == nil || s.store == nil || s.blobs == nil {
                return domain.StarGiftCollectibleRevision{}, fmt.Errorf("star gift collectible importer is not configured")
        }
        write.SlugPrefix = strings.ToLower(strings.TrimSpace(write.SlugPrefix))
        brandCollectibleAttributes(write.Models)
        brandCollectibleAttributes(write.Patterns)
        brandCollectibleAttributes(write.Backdrops)
        if err := domain.ValidateStarGiftCollectibleDraft(write); err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        if err := s.materializeCollectibleAttributes(ctx, write.Models); err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        if err := s.materializeCollectibleAttributes(ctx, write.Patterns); err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        return s.PublishCollectibleRevision(ctx, write)
}

func brandCollectibleAttributes(attributes []domain.StarGiftCollectibleAttribute) {
        for i := range attributes {
                attributes[i].Name = branding.UserVisibleText(strings.TrimSpace(attributes[i].Name), "")
        }
}

func (s *Service) materializeCollectibleAttributes(ctx context.Context, attributes []domain.StarGiftCollectibleAttribute) error {
        for i := range attributes {
                animation := attributes[i].Animation
                if animation == nil {
                        return domain.ErrStarGiftCollectibleInvalid
                }
                objectKey, err := s.blobs.Put(ctx, animation.TGS)
                if err != nil {
                        return fmt.Errorf("store collectible %s animation: %w", attributes[i].Kind, err)
                }
                documentID, err := randomPositiveInt64()
                if err != nil {
                        return err
                }
                accessHash, err := randomPositiveInt64()
                if err != nil {
                        return err
                }
                fileReference := make([]byte, 16)
                if _, err := rand.Read(fileReference); err != nil {
                        return fmt.Errorf("generate collectible file reference: %w", err)
                }
                attributes[i].Document = &domain.Document{
                        ID: documentID, AccessHash: accessHash, FileReference: fileReference,
                        Date: int(time.Now().Unix()), MimeType: "application/x-tgsticker",
                        Size: int64(len(animation.TGS)), DCID: s.dc,
                        Attributes: collectibleDocumentAttributes(attributes[i].Kind),
                        Thumbs:     collectibleDocumentThumbs(attributes[i].Kind),
                }
                attributes[i].Blob = &domain.FileBlob{
                        LocationKey: fmt.Sprintf("doc:%d", documentID), Backend: domain.MediaBackend(s.blobs.Name()),
                        ObjectKey: objectKey, Size: int64(len(animation.TGS)),
                        SHA256: append([]byte(nil), animation.SHA256...), MimeType: "application/x-tgsticker",
                }
        }
        return nil
}

// collectiblePatternPathThumb is a valid, inline PhotoPathSize placeholder.
// DrKLO's CACHE_TYPE_ALERT_PREVIEW_STATIC classifies a TGS document as an
// animated sticker only when document.thumbs is non-empty.  The placeholder is
// not used as the rendered collectible pattern: after classification Android
// downloads and decodes the document's full TGS first frame.  Keeping the
// placeholder inline avoids introducing a second downloadable blob and matches
// the shape used by official animated-sticker documents.
var collectiblePatternPathThumb = []byte{
        0x19, 0x06, 0xa5, 0x05, 0xdc, 0x61, 0x4d, 0x7e,
        0x78, 0x48, 0x04, 0x48, 0x04, 0x63, 0x6c, 0x7c,
        0x4e, 0x08, 0x9a, 0x4e, 0x07, 0xa2, 0x80, 0xa3,
        0x94, 0xba, 0xa1, 0x85, 0x83, 0x87, 0x48, 0x8c,
        0x4c, 0x8c, 0x4c, 0x9b, 0x55, 0xad, 0x55, 0x90,
        0x80, 0x9f, 0x86, 0xaa, 0x91, 0xaa, 0xab, 0x86,
        0x8a, 0x04, 0x58, 0x8e, 0x01, 0x4d, 0x91, 0x79,
        0x87, 0x03, 0x47, 0x06, 0x87, 0x03,
}

func collectibleDocumentThumbs(kind domain.StarGiftCollectibleAttributeKind) []domain.PhotoSize {
        if kind != domain.StarGiftCollectiblePattern {
                return nil
        }
        return []domain.PhotoSize{{
                Kind:  domain.PhotoSizeKindPath,
                Type:  "j",
                Bytes: append([]byte(nil), collectiblePatternPathThumb...),
        }}
}

func collectibleDocumentAttributes(kind domain.StarGiftCollectibleAttributeKind) []domain.DocumentAttribute {
        renderAttribute := domain.DocumentAttribute{Kind: domain.DocAttrSticker, Alt: "🎁"}
        if kind == domain.StarGiftCollectiblePattern {
                // DrKLO only applies StarGiftAttributeBackdrop.pattern_color when the
                // pattern is a text-color custom emoji. Without this the gradient is
                // visible but the collectible pattern is rendered with its raw fill.
                renderAttribute = domain.DocumentAttribute{Kind: domain.DocAttrCustomEmoji, Alt: "🎁", TextColor: true}
        }
        return []domain.DocumentAttribute{
                {Kind: domain.DocAttrImageSize, W: 512, H: 512},
                renderAttribute,
                {Kind: domain.DocAttrFilename, FileName: string(kind) + ".tgs"},
        }
}

func (s *Service) CollectiblePreview(ctx context.Context, giftID int64) (domain.StarGiftUpgradePreview, bool, error) {
        return s.collectiblePreview(ctx, giftID, 0)
}

// CollectiblePreviewSample returns the small randomized working set consumed by official-client
// upgrade rollers. The complete published pool remains available through CollectiblePreview for
// payments.getStarGiftUpgradeAttributes and the admin editor.
func (s *Service) CollectiblePreviewSample(ctx context.Context, giftID int64) (domain.StarGiftUpgradePreview, bool, error) {
        const attributesPerKind = 3
        return s.collectiblePreview(ctx, giftID, attributesPerKind)
}

func (s *Service) collectiblePreview(ctx context.Context, giftID int64, samplePerKind int) (domain.StarGiftUpgradePreview, bool, error) {
        if s == nil || s.store == nil || giftID <= 0 {
                return domain.StarGiftUpgradePreview{}, false, nil
        }
        revision, ok, err := s.store.ActiveCollectibleProjection(ctx, giftID, samplePerKind)
        if err != nil || !ok || !revision.Published {
                return domain.StarGiftUpgradePreview{}, false, err
        }
        return domain.StarGiftUpgradePreview{
                GiftID: giftID, Revision: revision.Revision, UpgradeStars: revision.UpgradeStars, SupplyTotal: revision.SupplyTotal,
                Issued: revision.Issued, Models: revision.Models, Patterns: revision.Patterns, Backdrops: revision.Backdrops,
                SlugPrefix: revision.SlugPrefix,
        }, true, nil
}

func (s *Service) CollectibleAvailability(ctx context.Context, giftIDs []int64) (map[int64]domain.StarGiftCollectibleAvailability, error) {
        if s == nil || s.store == nil || len(giftIDs) == 0 {
                return map[int64]domain.StarGiftCollectibleAvailability{}, nil
        }
        return s.store.CollectibleAvailability(ctx, giftIDs)
}

// ActiveCollectibleRevision (раунд 37) возвращает активную ревизию подарка
// с полными метаданными строк атрибутов — источник правки опубликованной
// ревизии «на месте» (SyncActiveCollectibleRevision) в админке.
func (s *Service) ActiveCollectibleRevision(ctx context.Context, giftID int64) (domain.StarGiftCollectibleRevision, bool, error) {
        if s == nil || s.store == nil || giftID <= 0 {
                return domain.StarGiftCollectibleRevision{}, false, nil
        }
        return s.store.ActiveCollectibleRevision(ctx, giftID)
}

// CollectibleRevision (раунд 37) возвращает ревизию коллекции по id —
// источник правки «на месте» и просмотр произвольной ревизии в админке.
func (s *Service) CollectibleRevision(ctx context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error) {
        if s == nil || s.store == nil || revisionID <= 0 {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftNotFound
        }
        return s.store.CollectibleRevision(ctx, revisionID)
}

// CollectibleRevisionSummaries (раунд 34/36) перечисляет ревизии коллекции
// в лёгкой проекции для выбора источника копирования атрибутов: непустой
// slug — по slug_prefix И gift_id; пустые выборки — последние ревизии всех
// коллекций (scope "all").
func (s *Service) CollectibleRevisionSummaries(ctx context.Context, giftID int64, slug string) ([]domain.StarGiftCollectibleRevisionSummary, string, error) {
        if s == nil || s.store == nil {
                return nil, "", nil
        }
        return s.store.CollectibleRevisionSummaries(ctx, giftID, slug)
}

// UpdateCatalogSettings публикует новую ревизию каталога без обязательной
// загрузки новой анимации: документ и блоб копируются из активной ревизии.
func (s *Service) UpdateCatalogSettings(ctx context.Context, write domain.StarGiftCatalogSettingsWrite) (domain.StarGiftCatalogEntry, error) {
        if s == nil || s.store == nil {
                return domain.StarGiftCatalogEntry{}, domain.ErrStarGiftNotFound
        }
        // Раунд 42: загруженная в окне редактирования анимация обязана
        // материализоваться в документ+blob — иначе store-гейт newAnimation
        // (Document/Blob != nil) не срабатывал и файл молча отбрасывался.
        if write.Animation != nil && (write.Document == nil || write.Blob == nil) {
                document, blob, err := s.materializeAnimationAsset(ctx, *write.Animation)
                if err != nil {
                        return domain.StarGiftCatalogEntry{}, err
                }
                write.Document, write.Blob = &document, &blob
        }
        entry, err := s.store.UpdateCatalogSettings(ctx, write)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return entry, err
}

// SetStarGiftAuctionSettings (раунд 34/36) применяет административные правки
// рабочего состояния аукциона (длительности раундов, минимум, даты,
// количество раундов, остаток подарков, последний номер) с пересчётом
// границ; агрегат живёт в lifecycle-хранилище.
func (s *Service) SetStarGiftAuctionSettings(ctx context.Context, write domain.StarGiftAuctionRuntimeWrite) (domain.StarGiftAuction, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftAuction{}, domain.ErrStarGiftAuctionUnavailable
        }
        return s.lifecycle.SetStarGiftAuctionSettings(ctx, write)
}

// SetCollectibleSupplyTotal (раунд 34) правит лимит возможных улучшенных
// подарков опубликованной ревизии коллекции: supply каталога может быть
// увеличен админом, лимит ревизии поднимается следом (только повышение).
func (s *Service) SetCollectibleSupplyTotal(ctx context.Context, write domain.StarGiftCollectibleSupplyWrite) (domain.StarGiftCollectibleRevision, error) {
        if s == nil || s.store == nil {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        revision, err := s.store.SetCollectibleSupplyTotal(ctx, write)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return revision, err
}

// AnimationMedia (раунд 37) — payload анимации активной ревизии вместе с
// mime: Lottie/TGS отдают нормализованный JSON (превью админки), медиа-
// форматы (.webp/.webm/.png) — исходные байты файла: из payload
// (memory-адаптер) или из контентно-адресного блоб-бэкенда по objectKey.
func (s *Service) AnimationMedia(ctx context.Context, giftID int64) (payload []byte, mime string, found bool, err error) {
        if s == nil || s.store == nil || giftID <= 0 {
                return nil, "", false, nil
        }
        raw, format, objectKey, ok, err := s.store.AnimationPayload(ctx, giftID)
        if err != nil || !ok {
                return nil, "", false, err
        }
        if format.IsLottieFamily() {
                // Превью админки: JSON, как и до раунда 37 (giftAnimation парсит его).
                return raw, "application/json; charset=utf-8", true, nil
        }
        if len(raw) > 0 {
                return raw, format.MimeType(), true, nil
        }
        if objectKey == "" {
                return nil, "", false, fmt.Errorf("star gift animation blob is missing")
        }
        if s.blobs == nil {
                return nil, "", false, fmt.Errorf("star gift blob backend is not configured")
        }
        data, err := s.blobs.Get(ctx, objectKey)
        if err != nil {
                return nil, "", false, fmt.Errorf("load star gift animation media: %w", err)
        }
        return data, format.MimeType(), true, nil
}

func (s *Service) CollectibleAnimationJSON(ctx context.Context, giftID int64, kind domain.StarGiftCollectibleAttributeKind, attributeID int64) ([]byte, bool, error) {
        if s == nil || s.store == nil {
                return nil, false, nil
        }
        return s.store.CollectibleAnimationJSON(ctx, giftID, kind, attributeID)
}

func (s *Service) UniqueBySlug(ctx context.Context, slug string) (domain.UniqueStarGift, bool, error) {
        if s == nil || s.store == nil {
                return domain.UniqueStarGift{}, false, nil
        }
        return s.store.UniqueBySlug(ctx, slug)
}

func (s *Service) UniqueByID(ctx context.Context, uniqueGiftID int64) (domain.UniqueStarGift, bool, error) {
        if s == nil || s.store == nil {
                return domain.UniqueStarGift{}, false, nil
        }
        return s.store.UniqueByID(ctx, uniqueGiftID)
}

func (s *Service) UniqueByIDs(ctx context.Context, uniqueGiftIDs []int64) (map[int64]domain.UniqueStarGift, error) {
        if s == nil || s.store == nil || len(uniqueGiftIDs) == 0 {
                return map[int64]domain.UniqueStarGift{}, nil
        }
        return s.store.UniqueByIDs(ctx, uniqueGiftIDs)
}

func (s *Service) ListUniqueByOwner(ctx context.Context, owner domain.Peer, limit int) ([]domain.UniqueStarGift, error) {
        if s == nil || s.store == nil || owner.ID <= 0 ||
                (owner.Type != domain.PeerTypeUser && owner.Type != domain.PeerTypeChannel) || limit <= 0 {
                return []domain.UniqueStarGift{}, nil
        }
        return s.store.ListUniqueByOwner(ctx, owner, min(limit, domain.MaxSavedStarGiftsLimit))
}

// ListUniqueThemeAvailable возвращает активные коллекции пользователя
// (владение или хостинг) с флагом theme_available — кандидаты в палитры
// сообщений и темы оформления чатов.
func (s *Service) ListUniqueThemeAvailable(ctx context.Context, userID int64, limit int) ([]domain.UniqueStarGift, error) {
        if s == nil || s.store == nil || userID <= 0 || limit <= 0 {
                return []domain.UniqueStarGift{}, nil
        }
        return s.store.ListUniqueThemeAvailable(ctx, userID, min(limit, domain.MaxSavedStarGiftsLimit))
}

// SetUniqueGiftThemePeer фиксирует peer, для которого коллекция установлена
// темой чата (starGiftUnique.theme_peer); uniqueGiftID<=0 снимает отметку.
func (s *Service) SetUniqueGiftThemePeer(ctx context.Context, uniqueGiftID int64, peer domain.Peer) error {
        if s == nil || s.store == nil {
                return nil
        }
        return s.store.SetUniqueGiftThemePeer(ctx, uniqueGiftID, peer)
}

func (s *Service) Upgrade(ctx context.Context, req domain.StarGiftUpgradeRequest) (domain.StarGiftUpgradeResult, error) {
        if s == nil || s.upgrades == nil {
                return domain.StarGiftUpgradeResult{}, fmt.Errorf("star gift upgrade store is not configured")
        }
        result, err := s.upgrades.UpgradeStarGift(ctx, req)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func (s *Service) UpgradeReceipt(ctx context.Context, userID int64, commandKey string) (domain.StarGiftUpgradeReceipt, bool, error) {
        if s == nil || s.upgrades == nil {
                return domain.StarGiftUpgradeReceipt{}, false, nil
        }
        return s.upgrades.StarGiftUpgradeReceipt(ctx, userID, commandKey)
}

// GrantUnique atomically assigns a freshly minted collectible to a user.
func (s *Service) GrantUnique(ctx context.Context, req domain.AdminStarGiftGrant) (domain.AdminStarGiftGrantResult, error) {
        if s == nil || s.upgrades == nil {
                return domain.AdminStarGiftGrantResult{}, fmt.Errorf("star gift upgrade store is not configured")
        }
        result, err := s.upgrades.GrantUniqueStarGift(ctx, req)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func (s *Service) Purchase(ctx context.Context, req domain.StarGiftPurchaseRequest) (domain.StarGiftPurchaseResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftPurchaseResult{}, domain.ErrStarGiftUnavailable
        }
        result, err := s.lifecycle.PurchaseStarGift(ctx, req)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

// IssuePurchaseForm creates one fresh payment intent. PostgreSQL persists the
// intent so server restarts cannot turn a valid checkout into an unbound
// payment. The bounded in-memory branch exists only for isolated RPC tests.
func (s *Service) IssuePurchaseForm(ctx context.Context, form domain.StarGiftPurchaseForm) (domain.StarGiftPurchaseForm, error) {
        if !validPurchaseForm(form) {
                return domain.StarGiftPurchaseForm{}, domain.ErrStarGiftFormPurposeInvalid
        }
        if s != nil && s.lifecycle != nil {
                return s.lifecycle.IssueStarGiftPurchaseForm(ctx, form)
        }
        if s == nil {
                return domain.StarGiftPurchaseForm{}, domain.ErrStarGiftUnavailable
        }
        s.formMu.Lock()
        defer s.formMu.Unlock()
        for key, existing := range s.forms {
                if existing.ExpiresAt < form.IssuedAt {
                        delete(s.forms, key)
                }
        }
        for attempt := 0; attempt < 8; attempt++ {
                formID, err := randomPositiveInt64()
                if err != nil {
                        return domain.StarGiftPurchaseForm{}, err
                }
                key := starGiftPurchaseFormKey{buyerUserID: form.BuyerUserID, formID: formID}
                if _, exists := s.forms[key]; exists {
                        continue
                }
                form.FormID = formID
                s.forms[key] = form
                return form, nil
        }
        return domain.StarGiftPurchaseForm{}, domain.ErrStarGiftUnavailable
}

// ValidatePurchaseForm is a read-only preflight used for precise RPC errors.
// The PostgreSQL purchase transaction repeats this validation while holding a
// row lock; callers must not treat this preflight as the atomicity boundary.
func (s *Service) ValidatePurchaseForm(ctx context.Context, req domain.StarGiftPurchaseRequest) error {
        if s != nil && s.lifecycle != nil {
                return s.lifecycle.ValidateStarGiftPurchaseForm(ctx, req)
        }
        if s == nil || req.FormID == 0 {
                return domain.ErrStarGiftFormExpired
        }
        s.formMu.Lock()
        defer s.formMu.Unlock()
        form, ok := s.forms[starGiftPurchaseFormKey{buyerUserID: req.BuyerUserID, formID: req.FormID}]
        if !ok || form.ExpiresAt < req.Date {
                return domain.ErrStarGiftFormExpired
        }
        return validatePurchaseFormIntent(form, req)
}

func validPurchaseForm(form domain.StarGiftPurchaseForm) bool {
        return form.FormID == 0 && form.BuyerUserID > 0 && form.To.ID > 0 &&
                (form.To.Type == domain.PeerTypeUser || form.To.Type == domain.PeerTypeChannel) &&
                form.GiftID > 0 && form.RevisionID > 0 && form.ChargeStars > 0 && form.IssuedAt > 0 &&
                form.ExpiresAt == form.IssuedAt+600 && len([]rune(form.Message)) <= 128
}

func validatePurchaseFormIntent(form domain.StarGiftPurchaseForm, req domain.StarGiftPurchaseRequest) error {
        if form.BuyerUserID != req.BuyerUserID || form.To != req.To || form.GiftID != req.GiftID ||
                form.IncludeUpgrade != req.IncludeUpgrade || form.HideName != req.HideName || form.Message != req.Message {
                return domain.ErrStarGiftFormPurposeInvalid
        }
        if form.RevisionID != req.RevisionID || form.ChargeStars != req.ChargeStars {
                return domain.ErrStarGiftFormAmountMismatch
        }
        return nil
}

func (s *Service) ListResale(ctx context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
        }
        return s.lifecycle.ListResaleStarGifts(ctx, filter)
}

func (s *Service) ValueInfo(ctx context.Context, uniqueGiftID int64) (domain.StarGiftValueInfo, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftValueInfo{}, domain.ErrStarGiftResaleUnavailable
        }
        return s.lifecycle.UniqueStarGiftValueInfo(ctx, uniqueGiftID)
}

func (s *Service) SetListing(ctx context.Context, req domain.StarGiftListingRequest) (domain.UniqueStarGift, error) {
        if s == nil || s.lifecycle == nil {
                return domain.UniqueStarGift{}, domain.ErrStarGiftResaleUnavailable
        }
        result, err := s.lifecycle.SetStarGiftListing(ctx, req)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func (s *Service) Transfer(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
        }
        return s.lifecycle.TransferStarGift(ctx, req)
}

func (s *Service) PurchaseResale(ctx context.Context, req domain.StarGiftResalePurchaseRequest) (domain.StarGiftTransferResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
        }
        result, err := s.lifecycle.PurchaseResaleStarGift(ctx, req)
        if err == nil {
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func (s *Service) SendOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        return s.lifecycle.SendStarGiftOffer(ctx, req)
}

func (s *Service) ResolveOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
        }
        return s.lifecycle.ResolveStarGiftOffer(ctx, req)
}

func (s *Service) ListCraft(ctx context.Context, userID, giftID int64, offset string, limit int) (domain.SavedStarGiftPage, error) {
        if s == nil || s.lifecycle == nil {
                return domain.SavedStarGiftPage{}, domain.ErrStarGiftCraftUnavailable
        }
        return s.lifecycle.ListCraftStarGifts(ctx, userID, giftID, offset, limit)
}

func (s *Service) Craft(ctx context.Context, req domain.StarGiftCraftRequest) (domain.StarGiftCraftResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftCraftResult{}, domain.ErrStarGiftCraftUnavailable
        }
        return s.lifecycle.CraftStarGift(ctx, req)
}

func (s *Service) AuctionState(ctx context.Context, userID, giftID int64, slug string, now int) (domain.StarGiftAuction, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftAuction{}, domain.ErrStarGiftAuctionUnavailable
        }
        return s.lifecycle.StarGiftAuctionState(ctx, userID, giftID, slug, now)
}

func (s *Service) ActiveAuctions(ctx context.Context, userID int64, now int) ([]domain.StarGiftAuction, error) {
        if s == nil || s.lifecycle == nil {
                return nil, domain.ErrStarGiftAuctionUnavailable
        }
        return s.lifecycle.ActiveStarGiftAuctions(ctx, userID, now)
}

func (s *Service) AuctionAcquired(ctx context.Context, userID, giftID int64) ([]domain.StarGiftAuctionAcquired, error) {
        if s == nil || s.lifecycle == nil {
                return nil, domain.ErrStarGiftAuctionUnavailable
        }
        return s.lifecycle.StarGiftAuctionAcquired(ctx, userID, giftID)
}

func (s *Service) BidAuction(ctx context.Context, req domain.StarGiftAuctionBidRequest) (domain.StarGiftAuction, domain.StarsBalance, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftAuction{}, domain.StarsBalance{}, domain.ErrStarGiftAuctionUnavailable
        }
        return s.lifecycle.BidStarGiftAuction(ctx, req)
}

func (s *Service) PrepaidUpgradeTarget(ctx context.Context, owner domain.Peer, hash string) (domain.SavedStarGift, int64, error) {
        if s == nil || s.lifecycle == nil {
                return domain.SavedStarGift{}, 0, domain.ErrStarGiftCollectibleUnavailable
        }
        return s.lifecycle.PrepaidUpgradeTarget(ctx, owner, hash)
}

func (s *Service) PrepayUpgrade(ctx context.Context, req domain.StarGiftPrepaidUpgradeRequest) (domain.StarGiftPrepaidUpgradeResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftPrepaidUpgradeResult{}, domain.ErrStarGiftCollectibleUnavailable
        }
        return s.lifecycle.PrepayStarGiftUpgrade(ctx, req)
}

func (s *Service) DropOriginalDetails(ctx context.Context, req domain.StarGiftDropOriginalDetailsRequest) (domain.StarGiftDropOriginalDetailsResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftDropOriginalDetailsResult{}, domain.ErrStarGiftCollectibleUnavailable
        }
        return s.lifecycle.DropStarGiftOriginalDetails(ctx, req)
}

func (s *Service) SetNotifications(ctx context.Context, userID, channelID int64, enabled bool) error {
        if s == nil || s.lifecycle == nil {
                return domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.SetStarGiftNotifications(ctx, userID, channelID, enabled)
}

func (s *Service) NotificationsEnabled(ctx context.Context, userID, channelID int64) (bool, error) {
        if s == nil {
                return false, domain.ErrStarGiftUnavailable
        }
        if s.lifecycle == nil {
                // Isolated memory/RPC adapters have no settings table; production's
                // persisted default is enabled, so preserve that wire behavior.
                return true, nil
        }
        return s.lifecycle.StarGiftNotificationsEnabled(ctx, userID, channelID)
}

func (s *Service) ResolveUserMessageRef(ctx context.Context, viewerUserID int64, msgID int) (domain.SavedStarGiftRef, bool, error) {
        if s == nil || s.store == nil {
                return domain.SavedStarGiftRef{}, false, nil
        }
        return s.store.ResolveUserMessageRef(ctx, viewerUserID, msgID)
}

func (s *Service) Withdraw(ctx context.Context, req domain.StarGiftWithdrawalRequest) (domain.StarGiftWithdrawal, error) {
        if s == nil || s.lifecycle == nil || s.withdrawal == nil {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        saved, found, err := s.store.GetByRef(ctx, req.Ref)
        if err != nil || !found || saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: req.UserID}) ||
                saved.UniqueGiftID == 0 || !saved.LifecycleStatus.Live() || saved.CanExportAt > req.Date {
                if err != nil {
                        return domain.StarGiftWithdrawal{}, err
                }
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftTransferUnavailable
        }
        unique, found, err := s.store.UniqueByID(ctx, saved.UniqueGiftID)
        if err != nil || !found || unique.Burned || unique.Owner != saved.Owner {
                if err != nil {
                        return domain.StarGiftWithdrawal{}, err
                }
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftTransferUnavailable
        }
        providerResult, err := s.withdrawal.CreateWithdrawal(ctx, StarGiftWithdrawalProviderRequest{UserID: req.UserID, Gift: unique})
        if err != nil {
                return domain.StarGiftWithdrawal{}, err
        }
        if strings.TrimSpace(providerResult.RequestID) == "" || strings.TrimSpace(providerResult.URL) == "" || providerResult.ExpiresAt <= req.Date {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        recorded, err := s.lifecycle.RecordStarGiftWithdrawal(ctx, req, s.withdrawal.Name(), providerResult.RequestID, providerResult.URL, providerResult.ExpiresAt)
        if err != nil {
                return domain.StarGiftWithdrawal{}, err
        }
        return recorded, nil
}

func (s *Service) ResolveWithdrawal(ctx context.Context, providerRequestID string) (domain.StarGiftWithdrawal, bool, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftWithdrawal{}, false, nil
        }
        return s.lifecycle.ResolveStarGiftWithdrawal(ctx, providerRequestID)
}

func (s *Service) CompleteWithdrawal(ctx context.Context, providerRequestID string, date int) (domain.StarGiftWithdrawal, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
        }
        return s.lifecycle.CompleteStarGiftWithdrawal(ctx, providerRequestID, date)
}

func (s *Service) TonBalance(ctx context.Context, userID int64) (int64, error) {
        if s == nil || s.lifecycle == nil {
                return 0, nil
        }
        return s.lifecycle.TonBalance(ctx, userID)
}

// AdminCreditTon (раунд 54; раунд 55 возвращает публичный transaction_id
// записанной строки — сервисное сообщение привязывается к транзакции).
func (s *Service) AdminCreditTon(ctx context.Context, userID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if s == nil || s.lifecycle == nil {
                return 0, "", domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.AdminCreditTon(ctx, userID, amount, reason, peer, date, title, desc)
}

// AdminDebitTon (раунд 55) — списание TON с пользовательского леджера от имени
// 777000 (команды служебных аккаунтов: средства со счёта отправителя).
func (s *Service) AdminDebitTon(ctx context.Context, userID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if s == nil || s.lifecycle == nil {
                return 0, "", domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.AdminDebitTon(ctx, userID, amount, reason, peer, date, title, desc)
}

// AdminCreditChannelStars (раунд 54; раунд 55 возвращает transaction_id) —
// выдача звёзд в канальный леджер (канал/мегагруппа).
func (s *Service) AdminCreditChannelStars(ctx context.Context, channelID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if s == nil || s.lifecycle == nil {
                return 0, "", domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.AdminCreditChannelStars(ctx, channelID, amount, reason, peer, date, title, desc)
}

// AdminCreditChannelTon (раунд 54; раунд 55 возвращает transaction_id) —
// выдача TON (нанотоны) в канальный леджер.
func (s *Service) AdminCreditChannelTon(ctx context.Context, channelID, amount int64,
        reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (int64, string, error) {
        if s == nil || s.lifecycle == nil {
                return 0, "", domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.AdminCreditChannelTon(ctx, channelID, amount, reason, peer, date, title, desc)
}

// EmojiStakeGame (раунд 55) — состояние игры «Emoji Stake» с ленивым созданием
// состояния (первое открытие меню игры выдаёт свежий game_hash).
func (s *Service) EmojiStakeGame(ctx context.Context, userID int64, now int) (domain.EmojiStakeState, error) {
        if s == nil || s.lifecycle == nil {
                return domain.EmojiStakeState{}, domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.EmojiStakeGame(ctx, userID, now)
}

// EmojiStakeSettle (раунд 55) — атомарный раунд «Emoji Stake»: списание ставки
// и зачисление выигрыша от имени 777000 (заголовок «Emoji Stake»).
func (s *Service) EmojiStakeSettle(ctx context.Context, req domain.EmojiStakeSettle) (domain.EmojiStakeResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.EmojiStakeResult{}, domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.EmojiStakeSettle(ctx, req)
}

func (s *Service) TonTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
        if s == nil || s.lifecycle == nil {
                return domain.TonTransactionPage{}, nil
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        return s.lifecycle.TonTransactions(ctx, userID, query)
}

func (s *Service) ChannelStarsBalance(ctx context.Context, channelID int64) (int64, error) {
        if s == nil || s.lifecycle == nil {
                return 0, nil
        }
        return s.lifecycle.ChannelStarsBalance(ctx, channelID)
}

func (s *Service) ChannelStarsTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarsTransactionPage{}, nil
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.StarsTransactionPage{}, err
        }
        return s.lifecycle.ChannelStarsTransactions(ctx, channelID, query)
}

func (s *Service) ChannelTonBalance(ctx context.Context, channelID int64) (int64, error) {
        if s == nil || s.lifecycle == nil {
                return 0, nil
        }
        return s.lifecycle.ChannelTonBalance(ctx, channelID)
}

func (s *Service) ChannelTonTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
        if s == nil || s.lifecycle == nil {
                return domain.TonTransactionPage{}, nil
        }
        query, err := domain.NormalizeStarsTransactionQuery(query)
        if err != nil {
                return domain.TonTransactionPage{}, err
        }
        return s.lifecycle.ChannelTonTransactions(ctx, channelID, query)
}

// TonTransactionsByID 按公开交易 ID 批量读取本人 TON 流水（ByID RPC，ton 分支）。
func (s *Service) TonTransactionsByID(ctx context.Context, userID int64, ids []string) ([]domain.TonTransaction, error) {
        if s == nil || s.lifecycle == nil || len(ids) == 0 {
                return nil, nil
        }
        return s.lifecycle.TonTransactionsByID(ctx, userID, ids)
}

// TonTotalReceived — «Всего поступлений» TON (раунд 47, статистика пополнения
// баланса): сумма кредитных проводок личного TON-леджера. Опционально:
// memory/lifecycle-хранилища без метода дают 0.
func (s *Service) TonTotalReceived(ctx context.Context, userID int64) (int64, error) {
        if s == nil || s.lifecycle == nil || userID <= 0 {
                return 0, nil
        }
        reader, ok := s.lifecycle.(interface {
                TonTotalReceived(ctx context.Context, userID int64) (int64, error)
        })
        if !ok {
                return 0, nil
        }
        return reader.TonTotalReceived(ctx, userID)
}

// TonReceivedDaily — дневные суммы кредитных проводок личного TON-леджера
// (раунд 49, график статистики баланса: TON-график для пользователя и бота).
// Опционально, как TonTotalReceived: хранилища без метода дают пустую серию,
// и RPC оставляет нейтральный StatsGraphError-стаб вместо графика.
func (s *Service) TonReceivedDaily(ctx context.Context, userID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.lifecycle == nil || userID <= 0 {
                return nil, nil
        }
        reader, ok := s.lifecycle.(interface {
                TonReceivedDaily(ctx context.Context, userID int64) ([]domain.StarsDailyPoint, error)
        })
        if !ok {
                return nil, nil
        }
        return reader.TonReceivedDaily(ctx, userID)
}

// ChannelStarsReceivedDaily — дневные суммы кредитных проводок канального
// Stars-леджера (раунд 49, график статистики баланса: звёздный график для
// каналов и групп). Опционально: без метода — пустая серия.
func (s *Service) ChannelStarsReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.lifecycle == nil || channelID <= 0 {
                return nil, nil
        }
        reader, ok := s.lifecycle.(interface {
                ChannelStarsReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error)
        })
        if !ok {
                return nil, nil
        }
        return reader.ChannelStarsReceivedDaily(ctx, channelID)
}

// ChannelTonReceivedDaily — дневные суммы кредитных проводок канального
// TON-леджера (раунд 49, график статистики баланса: TON-график для
// broadcast-каналов). Опционально: без метода — пустая серия.
func (s *Service) ChannelTonReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error) {
        if s == nil || s.lifecycle == nil || channelID <= 0 {
                return nil, nil
        }
        reader, ok := s.lifecycle.(interface {
                ChannelTonReceivedDaily(ctx context.Context, channelID int64) ([]domain.StarsDailyPoint, error)
        })
        if !ok {
                return nil, nil
        }
        return reader.ChannelTonReceivedDaily(ctx, channelID)
}

// ChannelStarsTransactionsByID 按公开交易 ID 批量读取频道 Stars 流水。
func (s *Service) ChannelStarsTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.StarsTransaction, error) {
        if s == nil || s.lifecycle == nil || len(ids) == 0 {
                return nil, nil
        }
        return s.lifecycle.ChannelStarsTransactionsByID(ctx, channelID, ids)
}

// ChannelTonTransactionsByID 按公开交易 ID 批量读取频道 TON 流水。
func (s *Service) ChannelTonTransactionsByID(ctx context.Context, channelID int64, ids []string) ([]domain.TonTransaction, error) {
        if s == nil || s.lifecycle == nil || len(ids) == 0 {
                return nil, nil
        }
        return s.lifecycle.ChannelTonTransactionsByID(ctx, channelID, ids)
}

func (s *Service) SweepLifecycle(ctx context.Context, now, limit int) error {
        if s == nil || s.lifecycle == nil {
                return nil
        }
        return s.lifecycle.SweepStarGiftLifecycle(ctx, now, limit)
}

func (s *Service) ListCollections(ctx context.Context, owner domain.Peer) ([]domain.StarGiftCollection, error) {
        return s.store.ListCollections(ctx, owner)
}

func (s *Service) CreateCollection(ctx context.Context, owner domain.Peer, title string, savedGiftIDs []int64) (domain.StarGiftCollection, error) {
        return s.store.CreateCollection(ctx, owner, title, savedGiftIDs)
}

func (s *Service) UpdateCollection(ctx context.Context, owner domain.Peer, collectionID int, patch domain.StarGiftCollectionPatch) (domain.StarGiftCollection, error) {
        return s.store.UpdateCollection(ctx, owner, collectionID, patch)
}

func (s *Service) DeleteCollection(ctx context.Context, owner domain.Peer, collectionID int) (bool, error) {
        return s.store.DeleteCollection(ctx, owner, collectionID)
}

func (s *Service) ReorderCollections(ctx context.Context, owner domain.Peer, collectionIDs []int) error {
        return s.store.ReorderCollections(ctx, owner, collectionIDs)
}

func (s *Service) SetPinned(ctx context.Context, owner domain.Peer, savedGiftIDs []int64) error {
        return s.store.SetPinned(ctx, owner, savedGiftIDs)
}

func (s *Service) RecordSavedGift(ctx context.Context, gift domain.SavedStarGift) (int64, error) {
        if gift.UniqueGiftID == 0 && gift.PrepaidUpgradeStars == 0 && gift.PrepaidUpgradeHash == "" && s.store != nil {
                availability, err := s.store.CollectibleAvailability(ctx, []int64{gift.GiftID})
                if err != nil {
                        return 0, err
                }
                if current, ok := availability[gift.GiftID]; ok && current.Issued < current.SupplyTotal {
                        var token [32]byte
                        if _, err := rand.Read(token[:]); err != nil {
                                return 0, fmt.Errorf("generate prepaid star gift upgrade hash: %w", err)
                        }
                        gift.PrepaidUpgradeHash = base64.RawURLEncoding.EncodeToString(token[:])
                }
        }
        return s.store.Create(ctx, gift)
}

func (s *Service) ListSaved(ctx context.Context, owner domain.Peer, excludeUnsaved bool, offset string, limit int) (domain.SavedStarGiftPage, error) {
        return s.ListSavedFiltered(ctx, domain.SavedStarGiftFilter{
                Owner: owner, ExcludeUnsaved: excludeUnsaved, Offset: offset, Limit: limit,
        })
}

func (s *Service) ListSavedFiltered(ctx context.Context, filter domain.SavedStarGiftFilter) (domain.SavedStarGiftPage, error) {
        offset := filter.Offset
        if len(offset) > domain.MaxStarGiftsOffsetBytes {
                filter.Offset = ""
        }
        if filter.Limit <= 0 || filter.Limit > domain.MaxSavedStarGiftsLimit {
                filter.Limit = domain.MaxSavedStarGiftsLimit
        }
        return s.store.ListByOwnerFiltered(ctx, filter)
}

func (s *Service) GetSaved(ctx context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, bool, error) {
        return s.store.GetByRef(ctx, ref)
}

func (s *Service) ResolveSavedIDs(ctx context.Context, owner domain.Peer, refs []domain.SavedStarGiftRef) ([]int64, error) {
        return s.store.ResolveSavedIDs(ctx, owner, refs)
}

func (s *Service) CountSaved(ctx context.Context, owner domain.Peer) (int, error) {
        return s.store.CountByOwner(ctx, owner)
}

func (s *Service) ToggleSaved(ctx context.Context, ref domain.SavedStarGiftRef, unsaved bool) (bool, error) {
        return s.store.SetUnsaved(ctx, ref, unsaved)
}

// ToggleSavedAggregate — продакшн-путь payments.saveStarGift (раунд 42): в
// одной транзакции обновляются unsaved/pinned_order агрегата и флаг saved во
// всех сервисных сообщениях о подарке (кнопки «показать/скрыть» в чате —
// обычный и уникальный подарок). Изолированные memory/RPC-адаптеры без
// lifecycle-хранилища продолжают работать через ToggleSaved.
func (s *Service) ToggleSavedAggregate(ctx context.Context, req domain.StarGiftSavedToggleRequest) (domain.SavedStarGift, bool, error) {
        if s == nil || s.lifecycle == nil {
                return domain.SavedStarGift{}, false, domain.ErrStarGiftUnavailable
        }
        return s.lifecycle.ToggleStarGiftSaved(ctx, req)
}

// Convert keeps the in-memory/catalog store primitive available to isolated
// tests and non-production adapters. RPC production paths must use
// ConvertAggregate so balance credit and terminal state cannot split.
func (s *Service) Convert(ctx context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, error) {
        saved, err := s.store.MarkConverted(ctx, ref)
        if err == nil {
                // Раунд 41: конвертация освобождает слот улучшения (issued-1) —
                // кэш каталога обязан уступить место свежему значению, иначе
                // клиент продолжает видеть устаревший сапплай улучшений и
                // доступность кнопки «Улучшить» (issued < supply_total).
                s.InvalidateStarGiftCatalog()
        }
        return saved, err
}

func (s *Service) ConvertAggregate(ctx context.Context, req domain.StarGiftConvertRequest) (domain.StarGiftConvertResult, error) {
        if s == nil || s.lifecycle == nil {
                return domain.StarGiftConvertResult{}, domain.ErrStarGiftUnavailable
        }
        result, err := s.lifecycle.ConvertStarGift(ctx, req)
        if err == nil {
                // Раунд 41: слот улучшения освобождён (issued-1) — инвалидируем
                // кэш каталога, чтобы сапплай улучшений обновился у всех клиентов
                // сразу после конвертации (симметрично пути Upgrade).
                s.InvalidateStarGiftCatalog()
        }
        return result, err
}

func randomPositiveInt64() (int64, error) {
        var raw [8]byte
        if _, err := rand.Read(raw[:]); err != nil {
                return 0, fmt.Errorf("generate star gift id: %w", err)
        }
        id := int64(binary.LittleEndian.Uint64(raw[:]) & 0x7fffffffffffffff)
        if id == 0 {
                id = 1
        }
        return id, nil
}

func (s *Service) GetWhitelistInfo(ctx context.Context, giftID, userID int64) (domain.GiftWhitelistInfo, error) {
        if s == nil || s.store == nil {
                return domain.NoWhitelist, nil
        }
        return s.store.GetWhitelistInfo(ctx, giftID, userID)
}

// GetWhitelistInfos — батч-проекция вайтлистов для страниц (один SQL-запрос на
// страницу). Подарки без строки в gift_whitelists отсутствуют в карте.
func (s *Service) GetWhitelistInfos(ctx context.Context, giftIDs []int64, userID int64) (map[int64]domain.GiftWhitelistInfo, error) {
        if s == nil || s.store == nil || len(giftIDs) == 0 {
                return map[int64]domain.GiftWhitelistInfo{}, nil
        }
        return s.store.GetWhitelistInfos(ctx, giftIDs, userID)
}

func (s *Service) ProcessAuctionRoundEnd(ctx context.Context, giftID int64, actualBids int) error {
        gift, ok, err := s.GiftByID(ctx, giftID)
        if err != nil || !ok {
                return domain.ErrStarGiftNotFound
        }

        if actualBids < gift.GiftsPerRound {
                burned := gift.GiftsPerRound - actualBids
                return s.store.BurnAuctionGifts(ctx, giftID, burned)
        }
        return nil
}
