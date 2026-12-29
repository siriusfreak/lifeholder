package apperr

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

var (
	reasonNoPartner = Reason{Unit: "nltoeslagen", Code: "no_partner", RPC: connect.CodeFailedPrecondition}
	reasonBusy      = Reason{Unit: "nltoeslagen", Code: "portal_busy", RPC: connect.CodeUnavailable, Retryable: true}
)

// The catalogue has the extension value, and it is no reason of its own: a unit's error carries
// the unit's reason.
func TestExtensionInCatalogue(t *testing.T) {
	s, ok := Lookup(commonv1.AppError_APP_ERROR_EXTENSION)
	if !ok || s.Reason != "extension" || s.RPC != connect.CodeUnknown || s.Retryable {
		t.Fatalf("Lookup(EXTENSION) = %+v, %v", s, ok)
	}
}

func TestExtensionError(t *testing.T) {
	sentinel := Extension(reasonNoPartner, "the claim needs the partner's income")
	err := fmt.Errorf("toeslagen: %w", sentinel.WithParams(map[string]string{"year": "2026"}).WithHint("lh://help/toeslagen").
		WithCause(errors.New("no partner row")))

	if got := err.Error(); got != "toeslagen: nltoeslagen.no_partner: the claim needs the partner's income: no partner row" {
		t.Errorf("Error() = %q", got)
	}
	if !errors.Is(err, sentinel) || errors.Is(err, Extension(reasonBusy, "")) || errors.Is(err, NotFound) {
		t.Error("errors.Is matches an extension error by its reason, and only by it")
	}
	if errors.Is(NotFound, sentinel) || errors.Is(New(commonv1.AppError_APP_ERROR_EXTENSION, ""), sentinel) {
		t.Error("a catalogue error or a reason-less extension error matched a unit's reason")
	}

	var ae *Error
	if !errors.As(err, &ae) {
		t.Fatal("errors.As")
	}
	if r, ok := ae.Extension(); !ok || r != reasonNoPartner {
		t.Errorf("Extension() = %+v, %v", r, ok)
	}
	s, ok := ae.Spec()
	if !ok || s != (Spec{Code: commonv1.AppError_APP_ERROR_EXTENSION, Reason: "nltoeslagen.no_partner", RPC: connect.CodeFailedPrecondition}) {
		t.Errorf("Spec() = %+v, %v", s, ok)
	}
	d := ae.Detail()
	if d.GetCode() != commonv1.AppError_APP_ERROR_EXTENSION || d.GetReason() != "nltoeslagen.no_partner" || d.GetRetryable() ||
		d.GetParams()["year"] != "2026" || d.GetHint() != "lh://help/toeslagen" {
		t.Errorf("Detail() = %v", d)
	}
	if d := Extension(reasonBusy, "").Detail(); !d.GetRetryable() || d.GetReason() != "nltoeslagen.portal_busy" {
		t.Errorf("a retryable reason's detail = %v", d)
	}
	if sentinel.Params != nil || sentinel.Hint != "" {
		t.Errorf("sentinel changed: %+v", sentinel)
	}
}

// A catalogue error answers as before; an extension error without a valid reason has no entry to
// answer with (the rpc interceptor makes it internal) and its detail is the catalogue's own.
func TestSpecOfCatalogueAndBrokenErrors(t *testing.T) {
	if s, ok := Conflict.Spec(); !ok || s.Reason != "conflict" || s.RPC != connect.CodeAlreadyExists {
		t.Errorf("Conflict.Spec() = %+v, %v", s, ok)
	}
	if _, ok := Conflict.Extension(); ok {
		t.Error("a catalogue error has no unit reason")
	}
	for _, e := range []*Error{
		New(commonv1.AppError_APP_ERROR_EXTENSION, "no reason"),
		Extension(Reason{Unit: "nl", Code: "Bad", RPC: connect.CodeInvalidArgument}, ""),
		Extension(Reason{Unit: "nl", Code: "no_rpc"}, ""),
	} {
		if s, ok := e.Spec(); ok {
			t.Errorf("Spec of %v = %+v", e, s)
		}
		if d := e.Detail(); d.GetReason() != "extension" {
			t.Errorf("Detail of %v = %v", e, d)
		}
	}
	if _, ok := New(commonv1.AppError(100000), "").Spec(); ok {
		t.Error("a code outside the catalogue has a spec")
	}
}

func TestReasonValidate(t *testing.T) {
	if err := reasonNoPartner.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Reason{
		{Unit: "", Code: "x", RPC: connect.CodeNotFound},
		{Unit: "nl_toeslagen", Code: "x", RPC: connect.CodeNotFound},
		{Unit: "NL", Code: "x", RPC: connect.CodeNotFound},
		{Unit: "nl", Code: "", RPC: connect.CodeNotFound},
		{Unit: "nl", Code: "no.partner", RPC: connect.CodeNotFound},
		{Unit: "nl", Code: "NoPartner", RPC: connect.CodeNotFound},
		{Unit: "nl", Code: strings.Repeat("a", 64), RPC: connect.CodeNotFound},
		{Unit: "nl", Code: "x"},
		{Unit: "nl", Code: "x", RPC: connect.Code(17)},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("Validate(%+v) passed", r)
		}
	}
}

func TestCheckReasons(t *testing.T) {
	if err := CheckReasons("nltoeslagen", []Reason{reasonNoPartner, reasonBusy}); err != nil {
		t.Fatal(err)
	}
	if err := CheckReasons("nltoeslagen", nil); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		unit    string
		reasons []Reason
		want    string
	}{
		"another unit's": {"nlbelasting", []Reason{reasonNoPartner}, "unit nlbelasting declares reason nltoeslagen.no_partner of unit nltoeslagen"},
		"twice":          {"nltoeslagen", []Reason{reasonNoPartner, reasonBusy, reasonNoPartner}, "nltoeslagen.no_partner twice"},
		"invalid":        {"nltoeslagen", []Reason{{Unit: "nltoeslagen", Code: "Bad", RPC: connect.CodeNotFound}}, `code "Bad"`},
	} {
		err := CheckReasons(c.unit, c.reasons)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestReasonLines(t *testing.T) {
	got := SortReasons([]Reason{reasonBusy, reasonNoPartner})
	if got[0] != reasonNoPartner || ReasonLine(got[0]) != "nltoeslagen.no_partner failed_precondition retryable=false" ||
		ReasonLine(got[1]) != "nltoeslagen.portal_busy unavailable retryable=true" {
		t.Errorf("SortReasons/ReasonLine = %v", got)
	}
}
