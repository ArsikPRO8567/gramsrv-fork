package memory

import (
        "context"
        "fmt"
        "math/rand/v2"
        "sort"
        "strconv"
        "strings"
        "sync"

        "telesrv/internal/domain"
)

// StarGiftStore 是 store.StarGiftStore 的内存实现。
type StarGiftStore struct {
        mu               sync.Mutex
        nextID           int64
        nextGiftID       int64
        nextRevID        int64
        gifts            []domain.SavedStarGift // 追加序
        catalog          map[int64]domain.StarGift
        revisions        map[int64]domain.StarGift
        enabled          map[int64]bool
        sortOrder        map[int64]int
        animations       map[int64][]byte
        collectibles     map[int64]domain.StarGiftCollectibleRevision
        uniqueByID       map[int64]domain.UniqueStarGift
        uniqueBySlug     map[string]int64
        collections      map[domain.Peer][]domain.StarGiftCollection
        whitelists       map[int64]domain.GiftWhitelistWrite
        nextAttributeID  int64
        nextCollectionID int
}

// NewStarGiftStore 创建内存 StarGiftStore。
func NewStarGiftStore() *StarGiftStore {
        return &StarGiftStore{
                catalog: make(map[int64]domain.StarGift), revisions: make(map[int64]domain.StarGift),
                enabled: make(map[int64]bool), sortOrder: make(map[int64]int), animations: make(map[int64][]byte),
                collectibles: make(map[int64]domain.StarGiftCollectibleRevision),
                uniqueByID:   make(map[int64]domain.UniqueStarGift), uniqueBySlug: make(map[string]int64),
                collections: make(map[domain.Peer][]domain.StarGiftCollection),
                whitelists:  make(map[int64]domain.GiftWhitelistWrite),
        }
}

// SeedCatalog installs valid immutable catalog snapshots for tests.
func (s *StarGiftStore) SeedCatalog(gifts []domain.StarGift) {
        s.mu.Lock()
        defer s.mu.Unlock()
        for _, gift := range gifts {
                if gift.RevisionID == 0 {
                        s.nextRevID++
                        gift.RevisionID = s.nextRevID
                }
                if gift.ID > s.nextGiftID {
                        s.nextGiftID = gift.ID
                }
                if gift.RevisionID > s.nextRevID {
                        s.nextRevID = gift.RevisionID
                }
                s.catalog[gift.ID] = gift
                s.revisions[gift.RevisionID] = gift
                s.enabled[gift.ID] = true
        }
}

func (s *StarGiftStore) Catalog(_ context.Context) ([]domain.StarGift, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]domain.StarGift, 0, len(s.catalog))
        for id, gift := range s.catalog {
                if s.enabled[id] {
                        out = append(out, gift)
                }
        }
        sort.Slice(out, func(i, j int) bool {
                if s.sortOrder[out[i].ID] == s.sortOrder[out[j].ID] {
                        return out[i].ID < out[j].ID
                }
                return s.sortOrder[out[i].ID] < s.sortOrder[out[j].ID]
        })
        return out, nil
}

func (s *StarGiftStore) CatalogGift(_ context.Context, giftID int64) (domain.StarGift, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        gift, ok := s.catalog[giftID]
        return gift, ok && s.enabled[giftID], nil
}

func (s *StarGiftStore) CatalogRevision(_ context.Context, revisionID int64) (domain.StarGift, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        gift, ok := s.revisions[revisionID]
        return gift, ok, nil
}

func (s *StarGiftStore) CreateCatalogRevision(_ context.Context, write domain.StarGiftCatalogWrite) (domain.StarGiftCatalogEntry, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        return s.createCatalogRevisionLocked(write)
}

func (s *StarGiftStore) createCatalogRevisionLocked(write domain.StarGiftCatalogWrite) (domain.StarGiftCatalogEntry, error) {
        giftID := write.GiftID
        if giftID == 0 {
                s.nextGiftID++
                giftID = s.nextGiftID
        } else if _, ok := s.catalog[giftID]; !ok {
                return domain.StarGiftCatalogEntry{}, domain.ErrStarGiftNotFound
        }
        s.nextRevID++
        gift := domain.StarGift{
                ID: giftID, RevisionID: s.nextRevID, Stars: write.Stars, ConvertStars: write.ConvertStars,
                Title: write.Title, Sticker: write.Document,
                Limited: write.Limited, SoldOut: write.SoldOut, Birthday: write.Birthday,
                RequirePremium: write.RequirePremium, LimitedPerUser: write.LimitedPerUser,
                PeerColorAvailable: write.PeerColorAvailable, Auction: write.Auction,
                AvailabilityRemains: write.AvailabilityRemains, AvailabilityTotal: write.AvailabilityTotal,
                AvailabilityResale: write.AvailabilityResale, FirstSaleDate: write.FirstSaleDate,
                LastSaleDate: write.LastSaleDate, ResellMinStars: write.ResellMinStars,
                ReleasedBy: write.ReleasedBy, PerUserTotal: write.PerUserTotal,
                PerUserRemains: write.PerUserTotal, LockedUntilDate: write.LockedUntilDate,
                AuctionSlug: write.AuctionSlug, GiftsPerRound: write.GiftsPerRound,
                AuctionStartDate: write.AuctionStartDate, UpgradeVariants: write.UpgradeVariants,
                Background: cloneStarGiftBackground(write.Background),
        }
        s.catalog[giftID] = gift
        s.revisions[gift.RevisionID] = gift
        s.enabled[giftID] = write.Enabled
        s.sortOrder[giftID] = write.SortOrder
        // Lottie хранит JSON для плеера админки; медиа-форматы (раунд 37) —
        // исходные байты анимации.
        s.animations[giftID] = append([]byte(nil), starGiftAnimationPayload(write.Animation)...)
        // Раунд 31: настройки вайтлиста пишутся вместе с ревизией, как в postgres-
        // адаптере (апсерт строки gift_whitelists в транзакции ревизии).
        if write.Whitelist != nil {
                s.whitelists[giftID] = cloneWhitelistWrite(write.Whitelist)
        }
        return domain.StarGiftCatalogEntry{Gift: gift, Enabled: write.Enabled, SortOrder: write.SortOrder}, nil
}

// starGiftAnimationPayload — Lottie хранит JSON для плеера админки; медиа-форматы
// (.webp/.webm/.png, раунд 37) — исходные байты анимации (в памяти они хранятся
// там же, в s.animations).
func starGiftAnimationPayload(animation domain.StarGiftAnimation) []byte {
        if !animation.SourceFormat.IsLottieFamily() {
                return animation.TGS
        }
        return animation.JSON
}

func cloneWhitelistWrite(value *domain.GiftWhitelistWrite) domain.GiftWhitelistWrite {
        cloned := *value
        cloned.AllowedBuyers = append([]string(nil), value.AllowedBuyers...)
        return cloned
}

// UpdateCatalogSettings создаёт новую ревизию без загрузки новой анимации
// (раунд 32): анимационные поля копируются из текущего активного подарка, всё
// остальное берётся из write. Совпадает с postgres-поведением по смыслу.
func (s *StarGiftStore) UpdateCatalogSettings(_ context.Context, write domain.StarGiftCatalogSettingsWrite) (domain.StarGiftCatalogEntry, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        current, ok := s.catalog[write.GiftID]
        if !ok {
                return domain.StarGiftCatalogEntry{}, domain.ErrStarGiftNotFound
        }
        s.nextRevID++
        gift := domain.StarGift{
                ID: write.GiftID, RevisionID: s.nextRevID, Stars: write.Stars, ConvertStars: write.ConvertStars,
                Title: write.Title, Sticker: current.Sticker,
                Limited: write.Limited, SoldOut: write.SoldOut, Birthday: write.Birthday,
                RequirePremium: write.RequirePremium, LimitedPerUser: write.LimitedPerUser,
                PeerColorAvailable: write.PeerColorAvailable, Auction: write.Auction,
                AvailabilityRemains: write.AvailabilityRemains, AvailabilityTotal: write.AvailabilityTotal,
                AvailabilityResale: current.AvailabilityResale, FirstSaleDate: current.FirstSaleDate,
                LastSaleDate: current.LastSaleDate, ResellMinStars: current.ResellMinStars,
                ReleasedBy: write.ReleasedBy, PerUserTotal: write.PerUserTotal,
                PerUserRemains: write.PerUserTotal, LockedUntilDate: write.LockedUntilDate,
                AuctionSlug: write.AuctionSlug, GiftsPerRound: write.GiftsPerRound,
                AuctionStartDate: write.AuctionStartDate, UpgradeVariants: write.UpgradeVariants,
                Background: cloneStarGiftBackground(write.Background),
        }
        animationJSON := s.animations[write.GiftID]
        // Раунд 34: опциональная замена анимации — тот же контракт, что и в
        // postgres-адаптере (новый документ/blob/анимационные столбцы).
        // Lottie хранит JSON для плеера админки; медиа-форматы (раунд 37) —
        // исходные байты анимации.
        if write.Animation != nil && write.Document != nil {
                animationJSON = append([]byte(nil), starGiftAnimationPayload(*write.Animation)...)
                gift.Sticker = *write.Document
        }
        s.catalog[write.GiftID] = gift
        s.revisions[gift.RevisionID] = gift
        s.enabled[write.GiftID] = write.Enabled
        s.sortOrder[write.GiftID] = write.SortOrder
        s.animations[write.GiftID] = animationJSON
        if write.Whitelist != nil {
                s.whitelists[write.GiftID] = cloneWhitelistWrite(write.Whitelist)
        }
        return domain.StarGiftCatalogEntry{Gift: gift, Enabled: write.Enabled, SortOrder: write.SortOrder}, nil
}

func cloneStarGiftBackground(value *domain.StarGiftBackground) *domain.StarGiftBackground {
        if value == nil {
                return nil
        }
        copy := *value
        return &copy
}

func (s *StarGiftStore) CreateCatalogBundle(_ context.Context, write domain.StarGiftCatalogBundleWrite) (domain.StarGiftCatalogBundleResult, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if write.Collectible != nil {
                collectibleWrite := *write.Collectible
                collectibleWrite.GiftID = write.Catalog.GiftID
                if collectibleWrite.GiftID == 0 {
                        collectibleWrite.GiftID = s.nextGiftID + 1
                }
                if err := domain.ValidateStarGiftCollectibleWrite(collectibleWrite); err != nil {
                        return domain.StarGiftCatalogBundleResult{}, err
                }
        }
        entry, err := s.createCatalogRevisionLocked(write.Catalog)
        if err != nil {
                return domain.StarGiftCatalogBundleResult{}, err
        }
        result := domain.StarGiftCatalogBundleResult{Catalog: entry}
        if write.Collectible != nil {
                collectibleWrite := *write.Collectible
                collectibleWrite.GiftID = entry.Gift.ID
                revision, err := s.publishCollectibleRevisionLocked(collectibleWrite)
                if err != nil {
                        return domain.StarGiftCatalogBundleResult{}, err
                }
                result.Collectible = &revision
                result.Catalog.Gift = s.catalog[entry.Gift.ID]
        }
        return result, nil
}

func (s *StarGiftStore) SetCatalogEnabled(_ context.Context, giftID int64, enabled bool) (bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if _, ok := s.catalog[giftID]; !ok {
                return false, domain.ErrStarGiftNotFound
        }
        changed := s.enabled[giftID] != enabled
        s.enabled[giftID] = enabled
        return changed, nil
}

func (s *StarGiftStore) SetCatalogSortOrder(_ context.Context, giftID int64, sortOrder int) (bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if _, ok := s.catalog[giftID]; !ok {
                return false, domain.ErrStarGiftNotFound
        }
        changed := s.sortOrder[giftID] != sortOrder
        s.sortOrder[giftID] = sortOrder
        return changed, nil
}

func (s *StarGiftStore) AnimationJSON(_ context.Context, giftID int64) ([]byte, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        raw, ok := s.animations[giftID]
        return append([]byte(nil), raw...), ok, nil
}

// AnimationPayload — memory-адаптер: Lottie возвращает JSON, медиа-форматы —
// исходные байты (в памяти они хранятся там же, в s.animations).
func (s *StarGiftStore) AnimationPayload(_ context.Context, giftID int64) ([]byte, domain.StarGiftAnimationFormat, string, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        gift, ok := s.catalog[giftID]
        if !ok {
                return nil, "", "", false, nil
        }
        format := domain.StarGiftAnimationLottie
        if gift.Sticker.MimeType == domain.StarGiftAnimationWEBP.MimeType() {
                format = domain.StarGiftAnimationWEBP
        } else if gift.Sticker.MimeType == domain.StarGiftAnimationWEBM.MimeType() {
                format = domain.StarGiftAnimationWEBM
        } else if gift.Sticker.MimeType == domain.StarGiftAnimationPNG.MimeType() {
                format = domain.StarGiftAnimationPNG
        }
        raw, _ := s.animations[giftID]
        return append([]byte(nil), raw...), format, "", true, nil
}

func (s *StarGiftStore) PublishCollectibleRevision(_ context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error) {
        if err := domain.ValidateStarGiftCollectibleWrite(write); err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        return s.publishCollectibleRevisionLocked(write)
}

func (s *StarGiftStore) publishCollectibleRevisionLocked(write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error) {
        if _, ok := s.catalog[write.GiftID]; !ok {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftNotFound
        }
        previous := s.collectibles[write.GiftID]
        revision := domain.StarGiftCollectibleRevision{
                ID: previous.ID + 1, GiftID: write.GiftID, Revision: previous.Revision + 1,
                UpgradeStars: write.UpgradeStars, SupplyTotal: write.SupplyTotal,
                SlugPrefix: strings.ToLower(strings.TrimSpace(write.SlugPrefix)), Published: true,
                CreatedBy:      write.Actor,
                OfficialGiftID: write.OfficialGiftID, SourceManifestSHA256: append([]byte(nil), write.SourceManifestSHA256...),
        }
        if revision.ID == 1 {
                revision.ID = write.GiftID*1000 + 1
        }
        revision.Models = s.allocateCollectibleAttributes(write.Models, revision.ID)
        revision.Patterns = s.allocateCollectibleAttributes(write.Patterns, revision.ID)
        revision.Backdrops = s.allocateCollectibleAttributes(write.Backdrops, revision.ID)
        s.collectibles[write.GiftID] = revision
        gift := s.catalog[write.GiftID]
        gift.UpgradeStars = revision.UpgradeStars
        gift.UpgradeTotal = revision.SupplyTotal
        gift.UpgradeIssued = revision.Issued
        s.catalog[write.GiftID] = gift
        return cloneCollectibleRevision(revision), nil
}

func (s *StarGiftStore) allocateCollectibleAttributes(in []domain.StarGiftCollectibleAttribute, revisionID int64) []domain.StarGiftCollectibleAttribute {
        out := make([]domain.StarGiftCollectibleAttribute, len(in))
        for i, attribute := range in {
                s.nextAttributeID++
                attribute.ID = s.nextAttributeID
                attribute.CollectibleRevisionID = revisionID
                out[i] = cloneCollectibleAttribute(attribute)
        }
        return out
}

func (s *StarGiftStore) ActiveCollectibleRevision(_ context.Context, giftID int64) (domain.StarGiftCollectibleRevision, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        revision, ok := s.collectibles[giftID]
        return cloneCollectibleRevision(revision), ok, nil
}

// CollectibleRevision возвращает сохранённую ревизию по id (в памяти
// хранится только активная ревизия каждого подарка).
func (s *StarGiftStore) CollectibleRevision(_ context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        for _, revision := range s.collectibles {
                if revision.ID == revisionID {
                        return cloneCollectibleRevision(revision), nil
                }
        }
        return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftNotFound
}

// SyncActiveCollectibleRevision (раунд 37) правит активную ревизию «на месте»:
// строки с ID обновляются (id сохраняются), без ID — добавляются,
// отсутствующие в форме — снимаются (задействованные выпущенными подарками —
// отказ). Зеркало postgres-адаптера для памяти.
func (s *StarGiftStore) SyncActiveCollectibleRevision(_ context.Context, write domain.StarGiftCollectibleWrite) (domain.StarGiftCollectibleRevision, error) {
        write.SlugPrefix = strings.ToLower(strings.TrimSpace(write.SlugPrefix))
        for i := range write.Models {
                if write.Models[i].ID > 0 && write.Models[i].Document != nil && write.Models[i].Blob == nil {
                        write.Models[i].ReuseDocument = true
                }
        }
        for i := range write.Patterns {
                if write.Patterns[i].ID > 0 && write.Patterns[i].Document != nil && write.Patterns[i].Blob == nil {
                        write.Patterns[i].ReuseDocument = true
                }
        }
        if err := domain.ValidateStarGiftCollectibleWrite(write); err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        active, ok := s.collectibles[write.GiftID]
        if !ok {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        issuedByKind := map[string]map[int64]int{
                string(domain.StarGiftCollectibleModel):    {},
                string(domain.StarGiftCollectiblePattern):  {},
                string(domain.StarGiftCollectibleBackdrop): {},
        }
        for _, unique := range s.uniqueByID {
                if unique.CollectibleRevisionID != active.ID {
                        continue
                }
                issuedByKind[string(domain.StarGiftCollectibleModel)][unique.Model.ID]++
                issuedByKind[string(domain.StarGiftCollectiblePattern)][unique.Pattern.ID]++
                issuedByKind[string(domain.StarGiftCollectibleBackdrop)][unique.Backdrop.ID]++
        }
        sync := func(kind domain.StarGiftCollectibleAttributeKind, current []domain.StarGiftCollectibleAttribute, incoming []domain.StarGiftCollectibleAttribute) ([]domain.StarGiftCollectibleAttribute, error) {
                kept := make(map[int64]struct{}, len(incoming))
                out := make([]domain.StarGiftCollectibleAttribute, 0, len(incoming))
                byID := make(map[int64]domain.StarGiftCollectibleAttribute, len(current))
                for _, attribute := range current {
                        byID[attribute.ID] = attribute
                }
                for _, attribute := range incoming {
                        if attribute.ID > 0 {
                                existing, ok := byID[attribute.ID]
                                if !ok {
                                        return nil, fmt.Errorf("%w: %s attribute %d does not belong to revision %d",
                                                domain.ErrStarGiftCollectibleInvalid, kind, attribute.ID, active.ID)
                                }
                                kept[attribute.ID] = struct{}{}
                                if attribute.Name == "" {
                                        attribute.Name = existing.Name
                                }
                                attribute.CollectibleRevisionID = active.ID
                                out = append(out, cloneCollectibleAttribute(attribute))
                                continue
                        }
                        clone := cloneCollectibleAttribute(attribute)
                        clone.ID = 0
                        clone.CollectibleRevisionID = 0
                        out = append(out, clone)
                }
                for _, attribute := range current {
                        if _, keep := kept[attribute.ID]; keep {
                                continue
                        }
                        if issuedByKind[string(kind)][attribute.ID] > 0 {
                                return nil, fmt.Errorf("%w: %s attribute %d is referenced by issued gifts",
                                        domain.ErrStarGiftCollectibleAttributeInUse, kind, attribute.ID)
                        }
                }
                // Перенумерация: обновлённые строки сохраняют id, новые получают их
                // в порядке добавления (после обновлённых).
                result := make([]domain.StarGiftCollectibleAttribute, 0, len(out))
                for _, attribute := range out {
                        if attribute.ID > 0 {
                                result = append(result, attribute)
                        }
                }
                for _, attribute := range out {
                        if attribute.ID == 0 {
                                s.nextAttributeID++
                                attribute.ID = s.nextAttributeID
                                attribute.CollectibleRevisionID = active.ID
                                result = append(result, attribute)
                        }
                }
                return result, nil
        }
        models, err := sync(domain.StarGiftCollectibleModel, active.Models, write.Models)
        if err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        patterns, err := sync(domain.StarGiftCollectiblePattern, active.Patterns, write.Patterns)
        if err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        backdrops, err := sync(domain.StarGiftCollectibleBackdrop, active.Backdrops, write.Backdrops)
        if err != nil {
                return domain.StarGiftCollectibleRevision{}, err
        }
        updated := active
        updated.UpgradeStars = write.UpgradeStars
        updated.SupplyTotal = write.SupplyTotal
        updated.SlugPrefix = write.SlugPrefix
        updated.CreatedBy = write.Actor
        updated.Models, updated.Patterns, updated.Backdrops = models, patterns, backdrops
        s.collectibles[write.GiftID] = updated
        gift := s.catalog[write.GiftID]
        gift.UpgradeStars = updated.UpgradeStars
        gift.UpgradeTotal = updated.SupplyTotal
        gift.UpgradeIssued = updated.Issued
        s.catalog[write.GiftID] = gift
        return cloneCollectibleRevision(updated), nil
}

// CollectibleRevisionFull (раунд 32) ищет ревизию по id среди всех подарков —
// источник копирования атрибутов в памяти.
func (s *StarGiftStore) CollectibleRevisionFull(_ context.Context, revisionID int64) (domain.StarGiftCollectibleRevision, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        for _, revision := range s.collectibles {
                if revision.ID == revisionID {
                        return cloneCollectibleRevision(revision), nil
                }
        }
        return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
}

// SetCollectibleSupplyTotal (раунд 34) правит лимит возможных улучшенных
// подарков опубликованной ревизии: повышение разрешено, значение ниже уже
// выпущенного количества отклоняется (зеркало postgres-адаптера и
// star_gift_collectible_supply_check).
func (s *StarGiftStore) SetCollectibleSupplyTotal(_ context.Context, write domain.StarGiftCollectibleSupplyWrite) (domain.StarGiftCollectibleRevision, error) {
        if write.GiftID <= 0 || write.SupplyTotal <= 0 {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        if _, ok := s.catalog[write.GiftID]; !ok {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftNotFound
        }
        revision, ok := s.collectibles[write.GiftID]
        if !ok || !revision.Published {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        if write.SupplyTotal < revision.Issued || write.SupplyTotal < revision.SupplyTotal {
                return domain.StarGiftCollectibleRevision{}, domain.ErrStarGiftCollectibleInvalid
        }
        revision.SupplyTotal = write.SupplyTotal
        s.collectibles[write.GiftID] = revision
        gift := s.catalog[write.GiftID]
        gift.UpgradeTotal = revision.SupplyTotal
        s.catalog[write.GiftID] = gift
        return cloneCollectibleRevision(revision), nil
}

// CollectibleRevisionSummaries (раунд 34/36) перечисляет ревизии коллекции
// в лёгкой проекции. В памяти хранится одна (активная) ревизия на подарок;
// непустой slug отбирает ревизии по slug_prefix И gift_id; если обе выборки
// пусты — ревизии всех подарков (scope "all"), как в postgres-адаптере.
func (s *StarGiftStore) CollectibleRevisionSummaries(_ context.Context, giftID int64, slug string) ([]domain.StarGiftCollectibleRevisionSummary, string, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]domain.StarGiftCollectibleRevisionSummary, 0, 1)
        trimmed := strings.ToLower(strings.TrimSpace(slug))
        if trimmed != "" {
                // Slug-режим: одна коллекция может быть опубликована разными подарками;
                // ревизии самого подарка включаются даже при сменившемся slug.
                for _, revision := range s.collectibles {
                        if revision.SlugPrefix != trimmed && revision.GiftID != giftID {
                                continue
                        }
                        out = append(out, collectibleRevisionSummary(revision))
                }
                sort.Slice(out, func(i, j int) bool {
                        if out[i].Revision != out[j].Revision {
                                return out[i].Revision > out[j].Revision
                        }
                        return out[i].RevisionID > out[j].RevisionID
                })
                if len(out) > 0 {
                        return out, "slug", nil
                }
        } else {
                revision, ok := s.collectibles[giftID]
                if ok {
                        out = append(out, collectibleRevisionSummary(revision))
                        return out, "gift", nil
                }
        }
        // Fallback: последние ревизии всех подарков (scope "all").
        for _, revision := range s.collectibles {
                out = append(out, collectibleRevisionSummary(revision))
        }
        sort.Slice(out, func(i, j int) bool {
                if out[i].Revision != out[j].Revision {
                        return out[i].Revision > out[j].Revision
                }
                return out[i].RevisionID > out[j].RevisionID
        })
        return out, "all", nil
}

func collectibleRevisionSummary(revision domain.StarGiftCollectibleRevision) domain.StarGiftCollectibleRevisionSummary {
        summary := domain.StarGiftCollectibleRevisionSummary{
                RevisionID: revision.ID, GiftID: revision.GiftID, Revision: revision.Revision,
                SlugPrefix:   revision.SlugPrefix,
                UpgradeStars: revision.UpgradeStars, SupplyTotal: revision.SupplyTotal, Issued: revision.Issued,
                ModelCount: len(revision.Models), PatternCount: len(revision.Patterns), BackdropCount: len(revision.Backdrops),
                CreatedBy: revision.CreatedBy, CreatedAt: revision.CreatedAt,
        }
        if revision.Published {
                summary.Status = "published"
        } else {
                summary.Status = "draft"
        }
        return summary
}

func (s *StarGiftStore) ActiveCollectibleProjection(_ context.Context, giftID int64, samplePerKind int) (domain.StarGiftCollectibleRevision, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        revision, ok := s.collectibles[giftID]
        if !ok {
                return domain.StarGiftCollectibleRevision{}, false, nil
        }
        projection := cloneCollectibleRevision(revision)
        projection.Models = projectCollectibleAttributes(projection.Models, domain.StarGiftCollectibleModel, samplePerKind)
        projection.Patterns = projectCollectibleAttributes(projection.Patterns, domain.StarGiftCollectiblePattern, samplePerKind)
        projection.Backdrops = projectCollectibleAttributes(projection.Backdrops, domain.StarGiftCollectibleBackdrop, samplePerKind)
        return projection, true, nil
}

func (s *StarGiftStore) CollectibleAvailability(_ context.Context, giftIDs []int64) (map[int64]domain.StarGiftCollectibleAvailability, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make(map[int64]domain.StarGiftCollectibleAvailability, len(giftIDs))
        for _, giftID := range giftIDs {
                revision, ok := s.collectibles[giftID]
                if !ok || !revision.Published {
                        continue
                }
                out[giftID] = domain.StarGiftCollectibleAvailability{
                        UpgradeStars: revision.UpgradeStars,
                        SupplyTotal:  revision.SupplyTotal,
                        Issued:       revision.Issued,
                }
        }
        return out, nil
}

func (s *StarGiftStore) CollectibleAnimationJSON(_ context.Context, giftID int64, kind domain.StarGiftCollectibleAttributeKind, attributeID int64) ([]byte, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        revision, ok := s.collectibles[giftID]
        if !ok {
                return nil, false, nil
        }
        var attributes []domain.StarGiftCollectibleAttribute
        switch kind {
        case domain.StarGiftCollectibleModel:
                attributes = revision.Models
        case domain.StarGiftCollectiblePattern:
                attributes = revision.Patterns
        default:
                return nil, false, nil
        }
        for _, attribute := range attributes {
                if attribute.ID == attributeID && attribute.Animation != nil {
                        return append([]byte(nil), attribute.Animation.JSON...), true, nil
                }
        }
        return nil, false, nil
}

func (s *StarGiftStore) UniqueBySlug(_ context.Context, slug string) (domain.UniqueStarGift, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        id, ok := s.uniqueBySlug[strings.ToLower(strings.TrimSpace(slug))]
        if !ok {
                return domain.UniqueStarGift{}, false, nil
        }
        unique, ok := s.uniqueByID[id]
        return unique, ok, nil
}

func (s *StarGiftStore) UniqueByID(_ context.Context, uniqueGiftID int64) (domain.UniqueStarGift, bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        unique, ok := s.uniqueByID[uniqueGiftID]
        return unique, ok, nil
}

func (s *StarGiftStore) UniqueByIDs(_ context.Context, uniqueGiftIDs []int64) (map[int64]domain.UniqueStarGift, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make(map[int64]domain.UniqueStarGift, len(uniqueGiftIDs))
        for _, id := range uniqueGiftIDs {
                if gift, ok := s.uniqueByID[id]; ok {
                        out[id] = gift
                }
        }
        return out, nil
}

// ListUniqueThemeAvailable returns active collectibles owned or hosted by the
// user with the theme_available flag set.
func (s *StarGiftStore) ListUniqueThemeAvailable(_ context.Context, userID int64, limit int) ([]domain.UniqueStarGift, error) {
        if userID <= 0 || limit <= 0 {
                return []domain.UniqueStarGift{}, nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]domain.UniqueStarGift, 0, min(limit, len(s.uniqueByID)))
        for _, gift := range s.uniqueByID {
                if gift.Burned || !gift.ThemeAvailable {
                        continue
                }
                if (gift.Owner.Type == domain.PeerTypeUser && gift.Owner.ID == userID) ||
                        (gift.Host.Type == domain.PeerTypeUser && gift.Host.ID == userID) {
                        out = append(out, gift)
                }
        }
        sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
        if len(out) > limit {
                out = out[:limit]
        }
        return out, nil
}

// SetUniqueGiftThemePeer records the peer a collectible is applied to as a
// chat theme (uniqueGiftID<=0 clears the marker for that peer).
func (s *StarGiftStore) SetUniqueGiftThemePeer(_ context.Context, uniqueGiftID int64, peer domain.Peer) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        for id, gift := range s.uniqueByID {
                if gift.ThemePeer == peer && gift.ID != uniqueGiftID {
                        gift.ThemePeer = domain.Peer{}
                        s.uniqueByID[id] = gift
                }
        }
        if uniqueGiftID <= 0 {
                return nil
        }
        gift, ok := s.uniqueByID[uniqueGiftID]
        if !ok || gift.Burned {
                return domain.ErrStarGiftNotFound
        }
        gift.ThemePeer = peer
        s.uniqueByID[uniqueGiftID] = gift
        return nil
}

func (s *StarGiftStore) ListUniqueByOwner(_ context.Context, owner domain.Peer, limit int) ([]domain.UniqueStarGift, error) {
        if owner.ID <= 0 || limit <= 0 {
                return []domain.UniqueStarGift{}, nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]domain.UniqueStarGift, 0, min(limit, len(s.uniqueByID)))
        for _, gift := range s.uniqueByID {
                if gift.Owner == owner && !gift.Burned && gift.OwnerAddress == "" {
                        out = append(out, gift)
                }
        }
        sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
        if len(out) > limit {
                out = out[:limit]
        }
        return out, nil
}

func (s *StarGiftStore) Create(_ context.Context, gift domain.SavedStarGift) (int64, error) {
        if !validSavedStarGift(gift) {
                return 0, domain.ErrStarGiftInvalid
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        s.nextID++
        gift.ID = s.nextID
        if gift.Owner.Type == domain.PeerTypeChannel && gift.SavedID == 0 {
                gift.SavedID = gift.ID
        }
        gift.Converted = false
        gift.LifecycleStatus = domain.StarGiftLifecycleActive
        s.gifts = append(s.gifts, gift)
        return gift.ID, nil
}

func (s *StarGiftStore) ListByOwner(_ context.Context, owner domain.Peer, excludeUnsaved bool, offset string, limit int) (domain.SavedStarGiftPage, error) {
        return s.ListByOwnerFiltered(context.Background(), domain.SavedStarGiftFilter{
                Owner: owner, ExcludeUnsaved: excludeUnsaved, Offset: offset, Limit: limit,
        })
}

func (s *StarGiftStore) ListByOwnerFiltered(_ context.Context, filter domain.SavedStarGiftFilter) (domain.SavedStarGiftPage, error) {
        owner, offset, limit := filter.Owner, filter.Offset, filter.Limit
        if !validStarGiftOwner(owner) {
                return domain.SavedStarGiftPage{}, nil
        }
        if limit <= 0 || limit > domain.MaxSavedStarGiftsLimit {
                limit = domain.MaxSavedStarGiftsLimit
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        matched := make([]domain.SavedStarGift, 0)
        for _, g := range s.gifts {
                if g.Owner != owner || !g.LifecycleStatus.Live() {
                        continue
                }
                if filter.ExcludeUnsaved && g.Unsaved {
                        continue
                }
                if filter.ExcludeSaved && !g.Unsaved {
                        continue
                }
                if filter.ExcludeUnique && g.UniqueGiftID != 0 {
                        continue
                }
                // Те же четыре непересекающиеся категории, что и в postgres-сторе:
                // обычные (бесконечные) / редкие без улучшения / редкие с доступным
                // улучшением / уникальные. exclude_unlimited оставляет ограниченные
                // и уникальные; upgradable/unupgradable действует только среди
                // ограниченных подарков.
                catalogLimited := false
                if gift, ok := s.catalog[g.GiftID]; ok {
                        catalogLimited = gift.Limited
                }
                if filter.ExcludeUnlimited && g.UniqueGiftID == 0 && !catalogLimited {
                        continue
                }
                rare := g.UniqueGiftID == 0 && catalogLimited
                upgradable := false
                if rare {
                        if gift, ok := s.catalog[g.GiftID]; ok {
                                upgradable = gift.UpgradeStars > 0 && gift.UpgradeIssued < gift.UpgradeTotal
                        }
                }
                if filter.ExcludeUpgradable && rare && upgradable {
                        continue
                }
                if filter.ExcludeUnupgradable && rare && !upgradable {
                        continue
                }
                if filter.PeerColorAvailable {
                        // Only theme_available collectibles qualify as message
                        // palettes (official peer_color_available filter).
                        if g.Unique == nil || !g.Unique.ThemeAvailable || g.Unique.Burned {
                                continue
                        }
                }
                if filter.CollectionID > 0 && !containsInt(g.CollectionIDs, filter.CollectionID) {
                        continue
                }
                matched = append(matched, g)
        }
        profileOrder := filter.CollectionID == 0
        sort.Slice(matched, func(i, j int) bool {
                if profileOrder {
                        iPinned := matched[i].PinnedOrder > 0
                        jPinned := matched[j].PinnedOrder > 0
                        if iPinned != jPinned {
                                return iPinned
                        }
                        if iPinned && matched[i].PinnedOrder != matched[j].PinnedOrder {
                                return matched[i].PinnedOrder < matched[j].PinnedOrder
                        }
                        // Раунд 21 (исправление): профильный порядок — по дате
                        // получения (новые сверху), синхронно с postgres-стором.
                        if matched[i].Date != matched[j].Date {
                                return matched[i].Date > matched[j].Date
                        }
                }
                return matched[i].ID > matched[j].ID
        })
        page := domain.SavedStarGiftPage{Count: len(matched)}
        cursor, hasCursor := domain.DecodeSavedStarGiftListCursor(offset)
        out := make([]domain.SavedStarGift, 0, limit+1)
        for _, g := range matched {
                if hasCursor {
                        if profileOrder {
                                // Порядок сегментов и ключей: pinned ASC, затем
                                // (Date DESC, ID DESC). Ключ курсора — последний
                                // отданный подарок; «после него» значит дата меньше,
                                // при равной дате — id меньше (см. postgres-версию).
                                if cursor.PinnedOrder > 0 {
                                        if g.PinnedOrder > 0 && (g.PinnedOrder < cursor.PinnedOrder ||
                                                g.PinnedOrder == cursor.PinnedOrder && (cursor.GiftDate == 0 && g.ID >= cursor.ID ||
                                                        cursor.GiftDate > 0 && (g.Date > cursor.GiftDate ||
                                                                g.Date == cursor.GiftDate && g.ID >= cursor.ID))) {
                                                continue
                                        }
                                } else if cursor.GiftDate > 0 && (g.PinnedOrder > 0 || g.Date > cursor.GiftDate ||
                                        g.Date == cursor.GiftDate && g.ID >= cursor.ID) ||
                                        cursor.GiftDate == 0 && (g.PinnedOrder > 0 || g.ID >= cursor.ID) {
                                        continue
                                }
                        } else if g.ID >= cursor.ID {
                                continue
                        }
                }
                out = append(out, g)
                if len(out) == limit+1 {
                        break
                }
        }
        if len(out) > limit {
                out = out[:limit]
                last := out[len(out)-1]
                pinnedOrder := 0
                if profileOrder {
                        pinnedOrder = last.PinnedOrder
                }
                page.NextOffset = domain.EncodeSavedStarGiftListCursorV2(pinnedOrder, last.Date, last.ID)
        }
        page.Gifts = out
        return page, nil
}

func (s *StarGiftStore) ResolveSavedIDs(_ context.Context, owner domain.Peer, refs []domain.SavedStarGiftRef) ([]int64, error) {
        if !validStarGiftOwner(owner) || len(refs) > domain.MaxStarGiftCollectionItems {
                return nil, domain.ErrStarGiftCollectibleInvalid
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]int64, 0, len(refs))
        seen := make(map[int64]struct{}, len(refs))
        for _, ref := range refs {
                if ref.Owner != owner || !ref.Valid() {
                        return nil, domain.ErrStarGiftNotFound
                }
                var id int64
                for _, gift := range s.gifts {
                        if s.savedStarGiftMatchesRef(gift, ref) && gift.LifecycleStatus.Live() {
                                id = gift.ID
                                break
                        }
                }
                if id == 0 {
                        return nil, domain.ErrStarGiftNotFound
                }
                if _, exists := seen[id]; exists {
                        return nil, domain.ErrStarGiftCollectibleInvalid
                }
                seen[id] = struct{}{}
                out = append(out, id)
        }
        return out, nil
}

func (s *StarGiftStore) GetByRef(_ context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, bool, error) {
        if !ref.Valid() {
                return domain.SavedStarGift{}, false, nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        for _, g := range s.gifts {
                if s.savedStarGiftMatchesRef(g, ref) {
                        return g, true, nil
                }
        }
        return domain.SavedStarGift{}, false, nil
}

func (s *StarGiftStore) ResolveUserMessageRef(_ context.Context, _ int64, _ int) (domain.SavedStarGiftRef, bool, error) {
        return domain.SavedStarGiftRef{}, false, nil
}

func (s *StarGiftStore) CountByOwner(_ context.Context, owner domain.Peer) (int, error) {
        if !validStarGiftOwner(owner) {
                return 0, nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        n := 0
        for _, g := range s.gifts {
                if g.Owner == owner && g.LifecycleStatus.Live() && !g.Unsaved {
                        n++
                }
        }
        return n, nil
}

func (s *StarGiftStore) SetUnsaved(_ context.Context, ref domain.SavedStarGiftRef, unsaved bool) (bool, error) {
        if !ref.Valid() {
                return false, domain.ErrStarGiftNotFound
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        for i := range s.gifts {
                if s.savedStarGiftMatchesRef(s.gifts[i], ref) && s.gifts[i].LifecycleStatus.Live() {
                        s.gifts[i].Unsaved = unsaved
                        // Раунд 25: страница коллекционного подарка по ссылке читает
                        // unsaved из агрегата unique_star_gifts (postgres выводит его
                        // JOIN'ом peer_star_gifts); синхронизируем копию в памяти.
                        if s.gifts[i].UniqueGiftID != 0 {
                                if unique, ok := s.uniqueByID[s.gifts[i].UniqueGiftID]; ok {
                                        unique.Unsaved = unsaved
                                        s.uniqueByID[s.gifts[i].UniqueGiftID] = unique
                                }
                        }
                        if unsaved && s.gifts[i].PinnedOrder > 0 {
                                removedOrder := s.gifts[i].PinnedOrder
                                s.gifts[i].PinnedOrder = 0
                                for j := range s.gifts {
                                        if s.gifts[j].Owner == ref.Owner && s.gifts[j].PinnedOrder > removedOrder {
                                                s.gifts[j].PinnedOrder--
                                        }
                                }
                        }
                        return true, nil
                }
        }
        return false, nil
}

// MarkDeleted switches a received regular gift into the terminal 'deleted'
// state (payments.deleteStarGift primitive path). No Stars are credited.
func (s *StarGiftStore) MarkDeleted(_ context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, error) {
	if !ref.Valid() {
		return domain.SavedStarGift{}, domain.ErrStarGiftNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.gifts {
		if s.savedStarGiftMatchesRef(s.gifts[i], ref) {
			if s.gifts[i].UniqueGiftID != 0 || !s.gifts[i].LifecycleStatus.Live() {
				return domain.SavedStarGift{}, domain.ErrStarGiftAlreadyUpgraded
			}
			if s.gifts[i].Converted {
				return domain.SavedStarGift{}, domain.ErrStarGiftAlreadyConverted
			}
			s.gifts[i].Converted = true
			s.gifts[i].LifecycleStatus = domain.StarGiftLifecycleDeleted
			s.gifts[i].Unsaved = true
			s.gifts[i].PinnedOrder = 0
			for collectionIndex := range s.collections[ref.Owner] {
				collection := &s.collections[ref.Owner][collectionIndex]
				next := collection.GiftIDs[:0]
				for _, giftID := range collection.GiftIDs {
					if giftID != s.gifts[i].ID {
						next = append(next, giftID)
					}
				}
				collection.GiftIDs = next
				collection.Hash = domain.StarGiftCollectionHash(collection.Title, collection.GiftIDs)
			}
			s.refreshCollectionMembershipsLocked(ref.Owner)
			return s.gifts[i], nil
		}
	}
	return domain.SavedStarGift{}, domain.ErrStarGiftNotFound
}

func (s *StarGiftStore) MarkConverted(_ context.Context, ref domain.SavedStarGiftRef) (domain.SavedStarGift, error) {
        if !ref.Valid() {
                return domain.SavedStarGift{}, domain.ErrStarGiftNotFound
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        for i := range s.gifts {
                if s.savedStarGiftMatchesRef(s.gifts[i], ref) {
                        if s.gifts[i].UniqueGiftID != 0 {
                                return domain.SavedStarGift{}, domain.ErrStarGiftAlreadyUpgraded
                        }
                        if s.gifts[i].Converted {
                                return domain.SavedStarGift{}, domain.ErrStarGiftAlreadyConverted
                        }
                        s.gifts[i].Converted = true
                        s.gifts[i].LifecycleStatus = domain.StarGiftLifecycleConverted
                        s.gifts[i].Unsaved = true
                        s.gifts[i].PinnedOrder = 0
                        // Раунд 41: конвертация редкого подарка с улучшениями
                        // освобождает слот улучшения — счётчик выпущенных улучшений
                        // активного пула уменьшается на 1 (не уходит в минус),
                        // зеркально postgres-реализации.
                        if revision, ok := s.collectibles[s.gifts[i].GiftID]; ok && revision.Published && revision.Issued > 0 {
                                revision.Issued--
                                s.collectibles[s.gifts[i].GiftID] = revision
                                if gift, ok := s.catalog[s.gifts[i].GiftID]; ok {
                                        gift.UpgradeIssued = revision.Issued
                                        s.catalog[s.gifts[i].GiftID] = gift
                                }
                        }
                        for collectionIndex := range s.collections[ref.Owner] {
                                collection := &s.collections[ref.Owner][collectionIndex]
                                next := collection.GiftIDs[:0]
                                for _, giftID := range collection.GiftIDs {
                                        if giftID != s.gifts[i].ID {
                                                next = append(next, giftID)
                                        }
                                }
                                collection.GiftIDs = next
                                collection.Hash = domain.StarGiftCollectionHash(collection.Title, collection.GiftIDs)
                        }
                        s.refreshCollectionMembershipsLocked(ref.Owner)
                        return s.gifts[i], nil
                }
        }
        return domain.SavedStarGift{}, domain.ErrStarGiftNotFound
}

func (s *StarGiftStore) ListCollections(_ context.Context, owner domain.Peer) ([]domain.StarGiftCollection, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        return cloneStarGiftCollections(s.collections[owner]), nil
}

func (s *StarGiftStore) CreateCollection(_ context.Context, owner domain.Peer, title string, savedGiftIDs []int64) (domain.StarGiftCollection, error) {
        title = strings.TrimSpace(title)
        if !validStarGiftOwner(owner) || title == "" || len([]rune(title)) > domain.MaxStarGiftCollectionTitleRunes {
                return domain.StarGiftCollection{}, domain.ErrStarGiftCollectibleInvalid
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        if len(s.collections[owner]) >= domain.MaxStarGiftCollectionsPerPeer {
                return domain.StarGiftCollection{}, domain.ErrStarGiftCollectionsFull
        }
        ids, err := s.validCollectionGiftIDsLocked(owner, savedGiftIDs)
        if err != nil {
                return domain.StarGiftCollection{}, err
        }
        s.nextCollectionID++
        collection := domain.StarGiftCollection{Owner: owner, CollectionID: s.nextCollectionID, Title: title, GiftIDs: ids, SortOrder: len(s.collections[owner])}
        collection.Hash = domain.StarGiftCollectionHash(collection.Title, collection.GiftIDs)
        s.collections[owner] = append(s.collections[owner], collection)
        s.refreshCollectionMembershipsLocked(owner)
        return collection, nil
}

func (s *StarGiftStore) UpdateCollection(_ context.Context, owner domain.Peer, collectionID int, patch domain.StarGiftCollectionPatch) (domain.StarGiftCollection, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        collections := s.collections[owner]
        index := -1
        for i := range collections {
                if collections[i].CollectionID == collectionID {
                        index = i
                        break
                }
        }
        if index < 0 {
                return domain.StarGiftCollection{}, domain.ErrStarGiftCollectionNotFound
        }
        collection := collections[index]
        if patch.Title != nil {
                title := strings.TrimSpace(*patch.Title)
                if title == "" || len([]rune(title)) > domain.MaxStarGiftCollectionTitleRunes {
                        return domain.StarGiftCollection{}, domain.ErrStarGiftCollectibleInvalid
                }
                collection.Title = title
        }
        deleteSet := make(map[int64]struct{}, len(patch.DeleteIDs))
        for _, id := range patch.DeleteIDs {
                deleteSet[id] = struct{}{}
        }
        next := make([]int64, 0, len(collection.GiftIDs)+len(patch.AddIDs))
        for _, id := range collection.GiftIDs {
                if _, deleted := deleteSet[id]; !deleted {
                        next = append(next, id)
                }
        }
        add, err := s.validCollectionGiftIDsLocked(owner, patch.AddIDs)
        if err != nil {
                return domain.StarGiftCollection{}, err
        }
        next = appendUniqueInt64(next, add...)
        if patch.Order != nil {
                order, err := s.validCollectionGiftIDsLocked(owner, patch.Order)
                if err != nil || !sameInt64Set(order, next) {
                        return domain.StarGiftCollection{}, domain.ErrStarGiftCollectibleInvalid
                }
                next = order
        }
        if len(next) > domain.MaxStarGiftCollectionItems {
                return domain.StarGiftCollection{}, domain.ErrStarGiftCollectibleInvalid
        }
        collection.GiftIDs = next
        collection.Hash = domain.StarGiftCollectionHash(collection.Title, collection.GiftIDs)
        collections[index] = collection
        s.collections[owner] = collections
        s.refreshCollectionMembershipsLocked(owner)
        return collection, nil
}

func (s *StarGiftStore) DeleteCollection(_ context.Context, owner domain.Peer, collectionID int) (bool, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        collections := s.collections[owner]
        for i := range collections {
                if collections[i].CollectionID == collectionID {
                        collections = append(collections[:i], collections[i+1:]...)
                        for j := range collections {
                                collections[j].SortOrder = j
                        }
                        s.collections[owner] = collections
                        s.refreshCollectionMembershipsLocked(owner)
                        return true, nil
                }
        }
        return false, nil
}

func (s *StarGiftStore) ReorderCollections(_ context.Context, owner domain.Peer, collectionIDs []int) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        collections := s.collections[owner]
        if len(collectionIDs) != len(collections) {
                return domain.ErrStarGiftCollectibleInvalid
        }
        byID := make(map[int]domain.StarGiftCollection, len(collections))
        for _, collection := range collections {
                byID[collection.CollectionID] = collection
        }
        next := make([]domain.StarGiftCollection, 0, len(collections))
        for order, id := range collectionIDs {
                collection, ok := byID[id]
                if !ok {
                        return domain.ErrStarGiftCollectibleInvalid
                }
                delete(byID, id)
                collection.SortOrder = order
                next = append(next, collection)
        }
        s.collections[owner] = next
        return nil
}

func (s *StarGiftStore) SetPinned(_ context.Context, owner domain.Peer, savedGiftIDs []int64) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        if len(savedGiftIDs) > domain.MaxPinnedStarGifts {
                return domain.ErrStarGiftCollectibleInvalid
        }
        ids, err := s.validCollectionGiftIDsLocked(owner, savedGiftIDs)
        if err != nil {
                return err
        }
        if len(ids) != len(savedGiftIDs) {
                return domain.ErrStarGiftCollectibleInvalid
        }
        order := make(map[int64]int, len(ids))
        for i, id := range ids {
                order[id] = i + 1
        }
        for i := range s.gifts {
                if s.gifts[i].Owner == owner {
                        s.gifts[i].PinnedOrder = order[s.gifts[i].ID]
                        if s.gifts[i].PinnedOrder > 0 {
                                s.gifts[i].Unsaved = false
                        }
                }
        }
        return nil
}

// refreshCollectionMembershipsLocked keeps the in-memory saved-gift projection
// equivalent to the PostgreSQL join projection. Callers must hold s.mu.
func (s *StarGiftStore) refreshCollectionMembershipsLocked(owner domain.Peer) {
        memberships := make(map[int64][]int)
        for _, collection := range s.collections[owner] {
                for _, giftID := range collection.GiftIDs {
                        memberships[giftID] = append(memberships[giftID], collection.CollectionID)
                }
        }
        for i := range s.gifts {
                if s.gifts[i].Owner != owner {
                        continue
                }
                s.gifts[i].CollectionIDs = append([]int(nil), memberships[s.gifts[i].ID]...)
        }
}

func (s *StarGiftStore) validCollectionGiftIDsLocked(owner domain.Peer, ids []int64) ([]int64, error) {
        if len(ids) > domain.MaxStarGiftCollectionItems {
                return nil, domain.ErrStarGiftCollectibleInvalid
        }
        out := make([]int64, 0, len(ids))
        seen := make(map[int64]struct{}, len(ids))
        for _, id := range ids {
                if _, ok := seen[id]; ok {
                        continue
                }
                valid := false
                for _, gift := range s.gifts {
                        if gift.ID == id && gift.Owner == owner && gift.LifecycleStatus.Live() {
                                valid = true
                                break
                        }
                }
                if !valid {
                        return nil, domain.ErrStarGiftNotFound
                }
                seen[id] = struct{}{}
                out = append(out, id)
        }
        return out, nil
}

func appendUniqueInt64(dst []int64, values ...int64) []int64 {
        seen := make(map[int64]struct{}, len(dst)+len(values))
        for _, id := range dst {
                seen[id] = struct{}{}
        }
        for _, id := range values {
                if _, ok := seen[id]; !ok {
                        seen[id] = struct{}{}
                        dst = append(dst, id)
                }
        }
        return dst
}

func sameInt64Set(a, b []int64) bool {
        if len(a) != len(b) {
                return false
        }
        seen := make(map[int64]int, len(a))
        for _, id := range a {
                seen[id]++
        }
        for _, id := range b {
                seen[id]--
                if seen[id] < 0 {
                        return false
                }
        }
        return true
}

func cloneCollectibleAttribute(in domain.StarGiftCollectibleAttribute) domain.StarGiftCollectibleAttribute {
        out := in
        if in.Document != nil {
                document := *in.Document
                out.Document = &document
        }
        if in.Animation != nil {
                animation := *in.Animation
                animation.JSON = append([]byte(nil), in.Animation.JSON...)
                animation.TGS = append([]byte(nil), in.Animation.TGS...)
                animation.SHA256 = append([]byte(nil), in.Animation.SHA256...)
                out.Animation = &animation
        }
        if in.Blob != nil {
                blob := *in.Blob
                out.Blob = &blob
        }
        return out
}

func cloneCollectibleRevision(in domain.StarGiftCollectibleRevision) domain.StarGiftCollectibleRevision {
        out := in
        out.SourceManifestSHA256 = append([]byte(nil), in.SourceManifestSHA256...)
        clone := func(attributes []domain.StarGiftCollectibleAttribute) []domain.StarGiftCollectibleAttribute {
                copy := make([]domain.StarGiftCollectibleAttribute, len(attributes))
                for i, attribute := range attributes {
                        copy[i] = cloneCollectibleAttribute(attribute)
                }
                return copy
        }
        out.Models = clone(in.Models)
        out.Patterns = clone(in.Patterns)
        out.Backdrops = clone(in.Backdrops)
        return out
}

func projectCollectibleAttributes(in []domain.StarGiftCollectibleAttribute, kind domain.StarGiftCollectibleAttributeKind, samplePerKind int) []domain.StarGiftCollectibleAttribute {
        out := in
        if samplePerKind > 0 {
                out = make([]domain.StarGiftCollectibleAttribute, 0, len(in))
                for _, attribute := range in {
                        if attribute.RarityKind != domain.StarGiftRarityPermille || attribute.RarityPermille <= 0 ||
                                (kind == domain.StarGiftCollectibleModel && attribute.Crafted) {
                                continue
                        }
                        out = append(out, attribute)
                }
                for i := 0; i < len(out) && i < samplePerKind; i++ {
                        j := i + rand.IntN(len(out)-i)
                        out[i], out[j] = out[j], out[i]
                }
                if len(out) > samplePerKind {
                        out = out[:samplePerKind]
                }
        }
        for i := range out {
                if out[i].Animation != nil {
                        out[i].Animation.JSON = nil
                        out[i].Animation.TGS = nil
                }
        }
        return out
}

func cloneStarGiftCollections(in []domain.StarGiftCollection) []domain.StarGiftCollection {
        out := make([]domain.StarGiftCollection, len(in))
        for i, collection := range in {
                out[i] = collection
                out[i].GiftIDs = append([]int64(nil), collection.GiftIDs...)
        }
        return out
}

func validSavedStarGift(g domain.SavedStarGift) bool {
        if g.GiftID == 0 || g.RevisionID == 0 || !validStarGiftOwner(g.Owner) {
                return false
        }
        switch g.Owner.Type {
        case domain.PeerTypeUser:
                return g.MsgID > 0 && g.SavedID == 0
        case domain.PeerTypeChannel:
                return g.MsgID == 0 && g.SavedID >= 0
        default:
                return false
        }
}

func validStarGiftOwner(owner domain.Peer) bool {
        return owner.ID != 0 && (owner.Type == domain.PeerTypeUser || owner.Type == domain.PeerTypeChannel)
}

func (s *StarGiftStore) savedStarGiftMatchesRef(g domain.SavedStarGift, ref domain.SavedStarGiftRef) bool {
        if g.Owner != ref.Owner {
                return false
        }
        if ref.Slug != "" {
                uniqueID, ok := s.uniqueBySlug[strings.ToLower(strings.TrimSpace(ref.Slug))]
                return ok && uniqueID != 0 && g.UniqueGiftID == uniqueID
        }
        switch ref.Owner.Type {
        case domain.PeerTypeUser:
                return g.MsgID == ref.MsgID
        case domain.PeerTypeChannel:
                return g.SavedID == ref.SavedID
        default:
                return false
        }
}

// GetWhitelistInfo mirrors the postgres whitelist projection: gifts without a
// whitelist record are allowed, not hidden and not numbered for everyone.
// Раунд 31: записи, созданные вместе с ревизией из админки, проецируются так же,
// как в postgres (allowed/hidden/disallow-флаги прогейтятся по apply_whitelist,
// numbered действует независимо).
func (s *StarGiftStore) GetWhitelistInfo(_ context.Context, giftID, userID int64) (domain.GiftWhitelistInfo, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        return s.whitelistInfoLocked(giftID, userID), nil
}

// GetWhitelistInfos — батч-вариант проекции вайтлистов для страницы подарков.
func (s *StarGiftStore) GetWhitelistInfos(_ context.Context, giftIDs []int64, userID int64) (map[int64]domain.GiftWhitelistInfo, error) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make(map[int64]domain.GiftWhitelistInfo, len(giftIDs))
        for _, giftID := range giftIDs {
                if _, ok := s.whitelists[giftID]; ok {
                        out[giftID] = s.whitelistInfoLocked(giftID, userID)
                }
        }
        return out, nil
}

// whitelistInfoLocked вычисляет спроецированное состояние строки вайтлиста для
// зрителя. Вызывается под s.mu; отсутствие строки — domain.NoWhitelist.
func (s *StarGiftStore) whitelistInfoLocked(giftID, userID int64) domain.GiftWhitelistInfo {
        row, ok := s.whitelists[giftID]
        if !ok {
                return domain.NoWhitelist
        }
        allowed := !row.Apply
        if row.Apply {
                id := strconv.FormatInt(userID, 10)
                for _, buyer := range row.AllowedBuyers {
                        if buyer == id {
                                allowed = true
                                break
                        }
                }
        }
        return domain.GiftWhitelistInfo{
                Allowed:          allowed,
                Hidden:           row.Apply && row.Hidden,
                Numbered:         row.Numbered,
                HasWhitelist:     true,
                DisallowUpgrades: row.Apply && row.DisallowUpgrades,
                DisallowResell:   row.Apply && row.DisallowResell,
                ApplyWhitelist:   row.Apply,
        }
}

// BurnAuctionGifts is a no-op in the in-memory adapter; auction supply is
// tracked by the catalog counters the memory store keeps directly.
func (s *StarGiftStore) BurnAuctionGifts(_ context.Context, giftID int64, count int) error {
        if count <= 0 {
                return nil
        }
        s.mu.Lock()
        defer s.mu.Unlock()
        gift, ok := s.catalog[giftID]
        if !ok {
                return domain.ErrStarGiftNotFound
        }
        gift.AvailabilityRemains = max(0, gift.AvailabilityRemains-count)
        s.catalog[giftID] = gift
        return nil
}
