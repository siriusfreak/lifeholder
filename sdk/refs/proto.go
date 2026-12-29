package refs

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// KindToProto is the RecordKind of a core subject kind ("tax_item" -> RECORD_KIND_TAX_ITEM). A
// unit's kind has none (it travels as RECORD_KIND_EXTENSION with its name, see ToProto), and
// neither has "extension".
func KindToProto(kind string) (commonv1.RecordKind, bool) {
	n, ok := protoconv.Parse(commonv1.RecordKind(0).Descriptor(), kind)
	if !ok || commonv1.RecordKind(n) == commonv1.RecordKind_RECORD_KIND_EXTENSION {
		return commonv1.RecordKind_RECORD_KIND_UNSPECIFIED, false
	}
	return commonv1.RecordKind(n), true
}

// KindFromProto is the subject kind of a core value, "" for the zero value, RECORD_KIND_EXTENSION
// (whose kind is the Ref's kind_name, KindOf) and unknown numbers.
func KindFromProto(k commonv1.RecordKind) string {
	if k == commonv1.RecordKind_RECORD_KIND_EXTENSION {
		return ""
	}
	return protoconv.Short(k)
}

// KindOf is the subject kind p points at: the short name of a core value, the kind_name of
// RECORD_KIND_EXTENSION; "" when they do not make a kind (see KeyFromProto for the reasons).
func KindOf(p *commonv1.Ref) string {
	k, err := kindFromRef(p)
	if err != nil {
		return ""
	}
	return k
}

// ToProto writes a resolved ref for the API: a core kind as its RecordKind value, a unit's kind
// as RECORD_KIND_EXTENSION, both with kind_name. A kind that is no subject kind at all ("",
// "Task", "a:b") is a wiring bug and fails with ErrUnknownKind; that every kind a resolver serves
// is core or declared by its unit is checked at startup (KindSet.CheckResolved) and by the refs
// test of server.
func ToProto(r Ref) (*commonv1.Ref, error) {
	k, ok := KindToProto(r.Kind)
	if !ok {
		if !ValidKindName(r.Kind) {
			return nil, fmt.Errorf("%w: %q is neither a RecordKind nor a unit's kind", ErrUnknownKind, r.Kind)
		}
		k = commonv1.RecordKind_RECORD_KIND_EXTENSION
	}
	out := &commonv1.Ref{Kind: k, KindName: r.Kind, Id: r.ID.String(), Label: r.Title, Url: r.URL, Name: r.Name,
		Date: r.Date}
	if r.Amount != "" && r.Currency != "" {
		out.Amount = &commonv1.Money{Amount: r.Amount, Currency: r.Currency}
	}
	return out, nil
}

// KeyToProto writes a key (no label or link) for the API.
func KeyToProto(k Key) (*commonv1.Ref, error) {
	return ToProto(Ref{Kind: k.Kind, ID: k.ID})
}

// KeyFromProto reads the record a request points at; label and url are output only and ignored.
// Errors are apperr.FieldError relative to the Ref ("kind", "kind_name", "id"; "" when p is nil).
// Whether a unit's kind exists in this composition is the caller's KindSet.Check (or the
// Registry's resolve): the shape is checked here.
func KeyFromProto(p *commonv1.Ref) (Key, error) {
	if p == nil {
		return Key{}, apperr.Field("", "required", "a record reference is required")
	}
	kind, err := kindFromRef(p)
	if err != nil {
		return Key{}, err
	}
	id, err := uuid.Parse(p.GetId())
	if err != nil || len(p.GetId()) != 36 {
		return Key{}, apperr.Field("id", "string.uuid", "must be a UUID")
	}
	return Key{Kind: kind, ID: id}, nil
}

// kindFromRef is the subject kind of p, or the field error that says why it has none.
func kindFromRef(p *commonv1.Ref) (string, error) {
	name := p.GetKindName()
	if p.GetKind() == commonv1.RecordKind_RECORD_KIND_EXTENSION {
		switch {
		case name == "":
			return "", apperr.Field("kind_name", "lifeholder.ref.kind_name", "kind_name is required for RECORD_KIND_EXTENSION")
		case !ValidKindName(name):
			return "", apperr.Field("kind_name", "string.pattern", "not a record kind")
		case IsCoreKind(name):
			return "", apperr.Field("kind_name", "lifeholder.ref.kind_name_core",
				"a core record kind is sent as its RecordKind value, not as RECORD_KIND_EXTENSION")
		}
		return name, nil
	}
	kind := KindFromProto(p.GetKind())
	switch {
	case kind == "":
		return "", apperr.Field("kind", "enum.defined_only", "unknown record kind")
	case name != "" && name != kind:
		return "", apperr.Field("kind_name", "lifeholder.ref.kind_name_mismatch", "kind_name does not match kind")
	}
	return kind, nil
}
