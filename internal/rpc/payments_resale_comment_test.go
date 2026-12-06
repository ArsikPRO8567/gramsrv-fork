package rpc

import (
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// Round 58 (item 4): market resale comment — the buyer attaches a message to
// inputInvoiceStarGiftResale; show_name=flags.2 makes it public, without the
// flag it is recipient-only (name_hidden on the wire action).
func TestResaleCommentFromInvoicePublicAndPrivate(t *testing.T) {
	text := "Happy birthday!"
	inv := &tg.InputInvoiceStarGiftResale{
		ShowName: true,
		Slug:     "slug",
		ToID:     &tg.InputPeerUser{UserID: 42},
	}
	inv.SetMessage(tg.TextWithEntities{Text: text})

	comment, entities, public := resaleCommentFromInvoice(inv)
	if comment != text || !public || entities != nil {
		t.Fatalf("public comment = %q public=%v entities=%v", comment, public, entities)
	}

	private := &tg.InputInvoiceStarGiftResale{Slug: "slug"}
	private.SetMessage(tg.TextWithEntities{Text: text})
	comment, _, public = resaleCommentFromInvoice(private)
	if comment != text || public {
		t.Fatalf("private comment = %q public=%v, want recipient-only", comment, public)
	}

	empty := &tg.InputInvoiceStarGiftResale{Slug: "slug"}
	if comment, _, _ = resaleCommentFromInvoice(empty); comment != "" {
		t.Fatalf("empty message = %q, want empty", comment)
	}
	if comment, _, _ = resaleCommentFromInvoice(nil); comment != "" {
		t.Fatalf("nil invoice = %q, want empty", comment)
	}
}

func TestApplyResaleCommentSetsMessageAndNameHidden(t *testing.T) {
	action := &domain.MessageStarGiftUniqueAction{}
	req := domain.StarGiftResalePurchaseRequest{
		Comment: "From the market", CommentPublic: false,
		CommentEntities: []domain.MessageEntity{{Type: "bold", Offset: 0, Length: 4}},
	}
	domain.ApplyResaleComment(action, req)
	if action.Message != "From the market" || !action.NameHidden || len(action.MessageEntities) != 1 {
		t.Fatalf("private action = %+v", action)
	}

	public := &domain.MessageStarGiftUniqueAction{}
	domain.ApplyResaleComment(public, domain.StarGiftResalePurchaseRequest{Comment: "Public", CommentPublic: true})
	if public.Message != "Public" || public.NameHidden {
		t.Fatalf("public action = %+v", public)
	}

	// Empty comment keeps the action untouched (resale without comment clears).
	clean := &domain.MessageStarGiftUniqueAction{}
	domain.ApplyResaleComment(clean, domain.StarGiftResalePurchaseRequest{})
	if clean.Message != "" || clean.NameHidden || clean.MessageEntities != nil {
		t.Fatalf("clean action = %+v", clean)
	}
}

// The wire projection must carry message + name_hidden on
// messageActionStarGiftUnique so clients render the persistent comment.
func TestUniqueGiftActionProjectionCarriesComment(t *testing.T) {
	viewer := int64(251000)
	action := &domain.MessageStarGiftUniqueAction{
		Gift:        domain.UniqueStarGift{ID: 7, Slug: "slug"},
		Transferred: true, Saved: true,
		Message:    "recipient only",
		NameHidden: true,
	}
	out, ok := tgMessageActionStarGiftUnique(action, viewer).(*tg.MessageActionStarGiftUnique)
	if !ok {
		t.Fatalf("projection = %T", out)
	}
	msg, ok := out.GetMessage()
	if !ok || msg.Text != "recipient only" {
		t.Fatalf("message = %v ok %v", msg, ok)
	}
	if !out.NameHidden {
		t.Fatal("name_hidden = false, want true for recipient-only comment")
	}

	public := &domain.MessageStarGiftUniqueAction{
		Gift:    domain.UniqueStarGift{ID: 7, Slug: "slug"},
		Message: "public note",
	}
	out, ok = tgMessageActionStarGiftUnique(public, viewer).(*tg.MessageActionStarGiftUnique)
	if !ok {
		t.Fatalf("projection = %T", out)
	}
	if _, ok := out.GetMessage(); !ok {
		t.Fatal("public comment missing on the wire")
	}
	if out.NameHidden {
		t.Fatal("name_hidden = true, want false for public comment")
	}

	// No comment → no message flag at all (transfer / resale without comment).
	plain := &domain.MessageStarGiftUniqueAction{Gift: domain.UniqueStarGift{ID: 7, Slug: "slug"}}
	out, _ = tgMessageActionStarGiftUnique(plain, viewer).(*tg.MessageActionStarGiftUnique)
	if _, ok := out.GetMessage(); ok {
		t.Fatal("message flag set without a comment")
	}
}
