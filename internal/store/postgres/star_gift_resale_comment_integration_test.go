package postgres

import (
        "context"
        "testing"
        "time"

        "telesrv/internal/domain"
)

// Раунд 64: комментарий покупателя с маркета в peer_star_gifts.
//
// 1) Покупка с публичным комментарием (show_name) — комментарий попадает в
//    профиль получателя: peer_star_gifts.message заполнен, name_hidden=false
//    (savedStarGift.message виден всем зрителям профиля).
// 2) Покупка с приватным комментарием — name_hidden=true: комментарий видит
//    только получатель.
// 3) Покупка БЕЗ комментария — унаследованный комментарий продавца удаляется
//    (message='').
// 4) Простая передача подарка другому пользователю — комментарий удаляется.
// 5) Продажа через оффер — комментарий владельца не переезжает к покупателю.
func TestStarGiftResaleCommentProfilePersistencePostgres(t *testing.T) {
        pool := testPool(t)
        ctx := context.Background()
        suffix := randomSuffix(t)
        now := int(time.Now().Unix())
        users := NewUserStore(pool)
        seller := createTestUser(t, ctx, users, "+1883"+suffix+"01", "CommentSeller", "")
        buyer := createTestUser(t, ctx, users, "+1883"+suffix+"02", "CommentBuyer", "")
        third := createTestUser(t, ctx, users, "+1883"+suffix+"03", "CommentThird", "")
        sellerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: seller.ID}
        buyerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: buyer.ID}
        thirdPeer := domain.Peer{Type: domain.PeerTypeUser, ID: third.ID}

        stars := NewStarsStore(pool)
        for _, u := range []domain.User{seller, buyer, third} {
                if _, _, err := stars.EnsureGrant(ctx, u.ID, 10000, now); err != nil {
                        t.Fatalf("grant: %v", err)
                }
        }

        gifts := NewStarGiftStore(pool)
        base := time.Now().UnixNano() & 0x7ffffffffffff000
        entry, err := gifts.CreateCatalogRevision(ctx, domain.StarGiftCatalogWrite{
                Title: "ResaleComment " + suffix, Stars: 50, ConvertStars: 20, Enabled: true,
                Document: collectibleTestDocument(base, "resale-comment.tgs"),
                Blob:     collectibleTestBlob(base, "resale-comment"), Animation: collectibleTestAnimation("resale-comment.tgs"),
                Actor: "integration", CommandID: "resale-comment-catalog-" + suffix,
        })
        if err != nil {
                t.Fatalf("catalog: %v", err)
        }
        if _, err := gifts.PublishCollectibleRevision(ctx, domain.StarGiftCollectibleWrite{
                GiftID: entry.Gift.ID, UpgradeStars: 100, SupplyTotal: 20, SlugPrefix: "rcm-" + suffix,
                Models: []domain.StarGiftCollectibleAttribute{
                        {Kind: domain.StarGiftCollectibleModel, Name: "M1", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 1000,
                                Document: collectibleTestDocumentPtr(base+1, "m1.tgs"), Blob: collectibleTestBlobPtr(base+1, "m1"), Animation: collectibleTestAnimationPtr("m1.tgs")},
                        {Kind: domain.StarGiftCollectibleModel, Name: "M2", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
                                Document: collectibleTestDocumentPtr(base+2, "m2.tgs"), Blob: collectibleTestBlobPtr(base+2, "m2"), Animation: collectibleTestAnimationPtr("m2.tgs")},
                },
                Patterns: []domain.StarGiftCollectibleAttribute{
                        {Kind: domain.StarGiftCollectiblePattern, Name: "P1", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 1000,
                                Document: collectibleTestPatternDocumentPtr(base+3, "p1.tgs"), Blob: collectibleTestBlobPtr(base+3, "p1"), Animation: collectibleTestAnimationPtr("p1.tgs")},
                        {Kind: domain.StarGiftCollectiblePattern, Name: "P2", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
                                Document: collectibleTestPatternDocumentPtr(base+4, "p2.tgs"), Blob: collectibleTestBlobPtr(base+4, "p2"), Animation: collectibleTestAnimationPtr("p2.tgs")},
                },
                Backdrops: []domain.StarGiftCollectibleAttribute{
                        {Kind: domain.StarGiftCollectibleBackdrop, Name: "Night", BackdropID: 77, CenterColor: 0x112233, EdgeColor: 0x223344, PatternColor: 0x334455, TextColor: 0xffffff, RarityKind: domain.StarGiftRarityPermille, RarityPermille: 1000},
                        {Kind: domain.StarGiftCollectibleBackdrop, Name: "Dawn", BackdropID: 78, CenterColor: 0xaabbcc, EdgeColor: 0x778899, PatternColor: 0xddeeff, TextColor: 0x111111, RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500},
                },
                Actor: "integration", CommandID: "resale-comment-pool-" + suffix,
        }); err != nil {
                t.Fatalf("pool: %v", err)
        }

        messages := NewMessageStore(pool)
        lifecycle := NewStarGiftLifecycleStore(pool, messages, 1_000_000, WithStarGiftMarketPolicy(domain.StarGiftMarketPolicy{
                StarsProceedsPermille: 900, TONProceedsPermille: 900,
        }))
        upgrades := NewStarGiftUpgradeStore(pool, messages, WithStarGiftLifecyclePolicy(domain.StarGiftLifecyclePolicy{
                TransferStars: 25, DropOriginalDetailsStars: 25, OfferMinStars: 1, CraftChancePermille: 500,
        }))

        readComment := func(savedID int64) (string, bool) {
                t.Helper()
                var message string
                var nameHidden bool
                if err := pool.QueryRow(ctx, `SELECT message, name_hidden FROM peer_star_gifts WHERE id=$1`, savedID).Scan(&message, &nameHidden); err != nil {
                        t.Fatalf("read comment: %v", err)
                }
                return message, nameHidden
        }
        // --- 0: seller получает экземпляр (покупка + улучшение до коллекционного).
        purchase := issueLifecyclePurchaseForm(t, ctx, lifecycle, domain.StarGiftPurchaseRequest{
                BuyerUserID: seller.ID, To: sellerPeer, GiftID: entry.Gift.ID, IncludeUpgrade: true,
                CommandKey: "resale-comment-purchase-0-" + suffix, Date: now,
        })
        bought, err := lifecycle.PurchaseStarGift(ctx, purchase)
        if err != nil {
                t.Fatalf("purchase: %v", err)
        }
        upgraded, err := upgrades.UpgradeStarGift(ctx, domain.StarGiftUpgradeRequest{
                UserID: seller.ID, Ref: domain.SavedStarGiftRef{Owner: sellerPeer, MsgID: bought.Saved.MsgID},
                RequirePrepaid: true, KeepOriginalDetails: true, CommandKey: "resale-comment-upgrade-0-" + suffix, Date: now + 1,
        })
        if err != nil {
                t.Fatalf("upgrade: %v", err)
        }

        // --- 1: публичный комментарий покупателя попадает в профиль получателя.
        listed1, err := lifecycle.SetStarGiftListing(ctx, domain.StarGiftListingRequest{
                ActorUserID: seller.ID, Ref: domain.SavedStarGiftRef{Owner: sellerPeer, MsgID: upgraded.Saved.MsgID},
                Amount: &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, Date: now + 2,
        })
        if err != nil {
                t.Fatalf("list step 1: %v", err)
        }
        resoldPublic, err := lifecycle.PurchaseResaleStarGift(ctx, domain.StarGiftResalePurchaseRequest{
                BuyerUserID: buyer.ID, Slug: listed1.Slug, To: buyerPeer,
                Amount:     domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, FormID: 31001,
                CommandKey: "resale-comment-public-" + suffix, Date: now + 3,
                Comment:    "Отличный подарок!", CommentPublic: true,
        })
        if err != nil {
                t.Fatalf("resale public: %v", err)
        }
        if message, nameHidden := readComment(resoldPublic.Saved.ID); message != "Отличный подарок!" || nameHidden {
                t.Fatalf("public comment not persisted to recipient profile: message=%q name_hidden=%v", message, nameHidden)
        }

        // --- 2: приватный комментарий — name_hidden=true, сообщение сохранено.
        listed2, err := lifecycle.SetStarGiftListing(ctx, domain.StarGiftListingRequest{
                ActorUserID: buyer.ID, Ref: domain.SavedStarGiftRef{Owner: buyerPeer, MsgID: resoldPublic.Saved.MsgID},
                Amount: &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, Date: now + 4,
        })
        if err != nil {
                t.Fatalf("list step 2: %v", err)
        }
        resoldPrivate, err := lifecycle.PurchaseResaleStarGift(ctx, domain.StarGiftResalePurchaseRequest{
                BuyerUserID: third.ID, Slug: listed2.Slug, To: thirdPeer,
                Amount:     domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, FormID: 31002,
                CommandKey: "resale-comment-private-" + suffix, Date: now + 5,
                Comment:    "Секретное поздравление", CommentPublic: false,
        })
        if err != nil {
                t.Fatalf("resale private: %v", err)
        }
        if message, nameHidden := readComment(resoldPrivate.Saved.ID); message != "Секретное поздравление" || !nameHidden {
                t.Fatalf("private comment not persisted: message=%q name_hidden=%v", message, nameHidden)
        }

        // --- 3: покупка без комментария удаляет унаследованный комментарий.
        listed3, err := lifecycle.SetStarGiftListing(ctx, domain.StarGiftListingRequest{
                ActorUserID: third.ID, Ref: domain.SavedStarGiftRef{Owner: thirdPeer, MsgID: resoldPrivate.Saved.MsgID},
                Amount: &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, Date: now + 6,
        })
        if err != nil {
                t.Fatalf("list step 3: %v", err)
        }
        resoldNoComment, err := lifecycle.PurchaseResaleStarGift(ctx, domain.StarGiftResalePurchaseRequest{
                BuyerUserID: buyer.ID, Slug: listed3.Slug, To: buyerPeer,
                Amount:     domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, FormID: 31003,
                CommandKey: "resale-comment-none-" + suffix, Date: now + 7,
        })
        if err != nil {
                t.Fatalf("resale without comment: %v", err)
        }
        if message, _ := readComment(resoldNoComment.Saved.ID); message != "" {
                t.Fatalf("inherited comment not cleared on market purchase without comment: %q", message)
        }

        // --- 4: покупка с комментарием, затем простая передача удаляет комментарий.
        listed4, err := lifecycle.SetStarGiftListing(ctx, domain.StarGiftListingRequest{
                ActorUserID: buyer.ID, Ref: domain.SavedStarGiftRef{Owner: buyerPeer, MsgID: resoldNoComment.Saved.MsgID},
                Amount: &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, Date: now + 8,
        })
        if err != nil {
                t.Fatalf("list step 4: %v", err)
        }
        resoldWithComment, err := lifecycle.PurchaseResaleStarGift(ctx, domain.StarGiftResalePurchaseRequest{
                BuyerUserID: seller.ID, Slug: listed4.Slug, To: sellerPeer,
                Amount:     domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, FormID: 31004,
                CommandKey: "resale-comment-transfer-prepare-" + suffix, Date: now + 9,
                Comment:    "Комментарий перед передачей", CommentPublic: true,
        })
        if err != nil {
                t.Fatalf("resale before transfer: %v", err)
        }
        if message, _ := readComment(resoldWithComment.Saved.ID); message == "" {
                t.Fatalf("comment lost before transfer")
        }
        transferred, err := lifecycle.TransferStarGift(ctx, domain.StarGiftTransferRequest{
                ActorUserID: seller.ID,
                Ref:         domain.SavedStarGiftRef{Owner: sellerPeer, MsgID: resoldWithComment.Saved.MsgID},
                To:          thirdPeer, ChargeStars: 25, FormID: 31005, CommandKey: "resale-comment-transfer-" + suffix, Date: now + 10,
        })
        if err != nil {
                t.Fatalf("transfer: %v", err)
        }
        if message, _ := readComment(transferred.Saved.ID); message != "" {
                t.Fatalf("comment not cleared on plain transfer: %q", message)
        }

        // --- 5: продажа через оффер — комментарий владельца не переезжает к покупателю.
        // third (владелец после передачи) выставляет подарок на маркет, buyer
        // покупает его с комментарием; затем seller отправляет buyer оффер,
        // buyer принимает: у нового владельца комментарий должен быть пуст.
        listed5, err := lifecycle.SetStarGiftListing(ctx, domain.StarGiftListingRequest{
                ActorUserID: third.ID, Ref: domain.SavedStarGiftRef{Owner: thirdPeer, MsgID: transferred.Saved.MsgID},
                Amount: &domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, Date: now + 11,
        })
        if err != nil {
                t.Fatalf("list step 5: %v", err)
        }
        withComment, err := lifecycle.PurchaseResaleStarGift(ctx, domain.StarGiftResalePurchaseRequest{
                BuyerUserID: buyer.ID, Slug: listed5.Slug, To: buyerPeer,
                Amount:     domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500}, FormID: 31006,
                CommandKey: "resale-comment-offer-prepare-" + suffix, Date: now + 12,
                Comment:    "Комментарий владельца до оффера", CommentPublic: true,
        })
        if err != nil {
                t.Fatalf("resale before offer: %v", err)
        }
        if message, _ := readComment(withComment.Saved.ID); message != "Комментарий владельца до оффера" {
                t.Fatalf("comment lost before offer: %q", message)
        }
        offer, err := lifecycle.SendStarGiftOffer(ctx, domain.StarGiftOfferRequest{
                BuyerUserID: seller.ID, Owner: buyerPeer, Slug: withComment.Unique.Slug,
                Price: domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: 500},
                Duration: 86400, RandomID: 918273645, Date: now + 13,
        })
        if err != nil {
                t.Fatalf("send offer: %v", err)
        }
        resolved, err := lifecycle.ResolveStarGiftOffer(ctx, domain.StarGiftResolveOfferRequest{
                OwnerUserID: buyer.ID, OfferMsgID: offer.Offer.OfferMsgID, Date: now + 14,
        })
        if err != nil {
                t.Fatalf("resolve offer: %v", err)
        }
        if resolved.Offer.Status != "accepted" {
                t.Fatalf("offer status = %q, want accepted", resolved.Offer.Status)
        }
        if resolved.Unique.Owner != sellerPeer {
                t.Fatalf("offer buyer owner = %+v, want %v", resolved.Unique.Owner, sellerPeer)
        }
        if message, _ := readComment(resolved.Saved.ID); message != "" {
                t.Fatalf("owner comment moved to offer buyer: %q", message)
        }
}
