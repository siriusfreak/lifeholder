package refs

import (
	"errors"
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

func TestKindProto(t *testing.T) {
	for kind, want := range map[string]commonv1.RecordKind{
		"transaction": commonv1.RecordKind_RECORD_KIND_TRANSACTION, "tax_item": commonv1.RecordKind_RECORD_KIND_TAX_ITEM,
		"mail_extraction": commonv1.RecordKind_RECORD_KIND_MAIL_EXTRACTION,
	} {
		got, ok := KindToProto(kind)
		if !ok || got != want || KindFromProto(got) != kind {
			t.Errorf("KindToProto(%s) = %v, %v", kind, got, ok)
		}
	}
	for _, kind := range []string{"", "unspecified", "extension", "Task", "no_such_kind"} {
		if k, ok := KindToProto(kind); ok {
			t.Errorf("KindToProto(%q) = %v", kind, k)
		}
	}
	if k := KindFromProto(commonv1.RecordKind_RECORD_KIND_EXTENSION); k != "" {
		t.Errorf("KindFromProto(EXTENSION) = %q, want no kind", k)
	}
	if k := KindFromProto(commonv1.RecordKind(999)); k != "" {
		t.Errorf("KindFromProto(999) = %q", k)
	}
}

func TestRefProto(t *testing.T) {
	id := uuid.MustParse("3f1c0a4e-8b2d-4c6e-9f00-1a2b3c4d5e6f")
	p, err := ToProto(Ref{Kind: "task", ID: id, Title: "Pay rent", URL: "/tasks?open=task:" + id.String()})
	if err != nil || p.GetKind() != commonv1.RecordKind_RECORD_KIND_TASK || p.GetId() != id.String() ||
		p.GetLabel() != "Pay rent" || p.GetUrl() == "" {
		t.Fatalf("ToProto = %v, %v", p, err)
	}
	if p.GetKindName() != "task" {
		t.Errorf("ToProto(task).kind_name = %q", p.GetKindName())
	}
	k, err := KeyFromProto(p)
	if err != nil || k != (Key{Kind: "task", ID: id}) {
		t.Errorf("KeyFromProto = %v, %v", k, err)
	}
	for _, bad := range []string{"", "Task", "tax:item", "unspecified", "extension"} {
		if _, err := ToProto(Ref{Kind: bad, ID: id}); !errors.Is(err, ErrUnknownKind) {
			t.Errorf("ToProto(%q) = %v, want ErrUnknownKind", bad, err)
		}
	}
	if p, err := KeyToProto(Key{Kind: "document", ID: id}); err != nil || p.GetKind() != commonv1.RecordKind_RECORD_KIND_DOCUMENT {
		t.Errorf("KeyToProto = %v, %v", p, err)
	}
	for _, c := range []struct {
		in    *commonv1.Ref
		field string
	}{
		{nil, ""},
		{&commonv1.Ref{Id: id.String()}, "kind"},
		{&commonv1.Ref{Kind: 999, Id: id.String()}, "kind"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, Id: "task:" + id.String()}, "id"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, Id: "{" + id.String() + "}"}, "id"},
		// kind_name, when given for a core value, must name it.
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, KindName: "case", Id: id.String()}, "kind_name"},
		// RECORD_KIND_EXTENSION needs a unit's kind in kind_name: not none, not a malformed one, not a
		// core kind (which is sent as its own value), not "extension" itself.
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, Id: id.String()}, "kind_name"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "Letter", Id: id.String()}, "kind_name"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "task", Id: id.String()}, "kind_name"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "extension", Id: id.String()}, "kind_name"},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "nltoeslagen_letter", Id: "x"}, "id"},
	} {
		_, err := KeyFromProto(c.in)
		var fe *apperr.FieldError
		if !errors.As(err, &fe) || fe.Field != c.field {
			t.Errorf("KeyFromProto(%v) = %v, want a %q field error", c.in, err, c.field)
		}
	}
}

// A unit's kind travels as RECORD_KIND_EXTENSION with its name, and reads back as the same key; a
// core kind sent with its (matching) kind_name reads as before.
func TestExtensionRefProto(t *testing.T) {
	id := uuid.MustParse("3f1c0a4e-8b2d-4c6e-9f00-1a2b3c4d5e6f")
	p, err := ToProto(Ref{Kind: "nltoeslagen_letter", ID: id, Title: "Beschikking 2026", URL: "/x?open=nltoeslagen_letter:" + id.String(),
		Amount: "12.00", Currency: "EUR"})
	if err != nil || p.GetKind() != commonv1.RecordKind_RECORD_KIND_EXTENSION || p.GetKindName() != "nltoeslagen_letter" ||
		p.GetLabel() != "Beschikking 2026" || p.GetAmount().GetAmount() != "12.00" {
		t.Fatalf("ToProto = %v, %v", p, err)
	}
	k, err := KeyFromProto(p)
	if err != nil || k != (Key{Kind: "nltoeslagen_letter", ID: id}) {
		t.Errorf("KeyFromProto = %v, %v", k, err)
	}
	if got := KindOf(p); got != "nltoeslagen_letter" {
		t.Errorf("KindOf = %q", got)
	}
	if p, err := KeyToProto(Key{Kind: "nltoeslagen_letter", ID: id}); err != nil || p.GetKind() != commonv1.RecordKind_RECORD_KIND_EXTENSION {
		t.Errorf("KeyToProto = %v, %v", p, err)
	}
	core := &commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_DOCUMENT, KindName: "document", Id: id.String()}
	if k, err := KeyFromProto(core); err != nil || k.Kind != "document" {
		t.Errorf("KeyFromProto(document with kind_name) = %v, %v", k, err)
	}
	for _, p := range []*commonv1.Ref{nil, {}, {Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION}, {Kind: commonv1.RecordKind_RECORD_KIND_TASK, KindName: "case"}} {
		if got := KindOf(p); got != "" {
			t.Errorf("KindOf(%v) = %q, want none", p, got)
		}
	}
}

// The proto's own rules (protovalidate, what the RPC interceptor checks before Go sees a request)
// agree with KeyFromProto on RECORD_KIND_EXTENSION.
func TestRefValidateRules(t *testing.T) {
	id := uuid.NewString()
	for _, c := range []struct {
		ref *commonv1.Ref
		ok  bool
	}{
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, Id: id}, true},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, KindName: "task", Id: id}, true},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "nltoeslagen_letter", Id: id}, true},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, Id: id}, false},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: "Letter", Id: id}, false},
		{&commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_EXTENSION, KindName: strings.Repeat("a", 64), Id: id}, false},
	} {
		if err := protovalidate.Validate(c.ref); (err == nil) != c.ok {
			t.Errorf("Validate(%v) = %v, want ok=%v", c.ref, err, c.ok)
		}
	}
}
