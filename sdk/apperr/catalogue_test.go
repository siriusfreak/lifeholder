package apperr

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

var update = flag.Bool("update", false, "rewrite testdata/app_errors.golden from the catalogue")

const golden = "testdata/app_errors.golden"

// agentCodes are the MCP error codes of AGENT-FIRST §3.1: the catalogue has them before the MCP
// adapter answers with them.
var agentCodes = []string{"invalid_argument", "not_found", "stale_plan", "plan_expired", "needs_approval",
	"forbidden_scope", "budget_exceeded", "rate_limited", "conflict"}

// Every value carries its option, the reason is the value's name, reasons are unique, and the Code
// enum is numbered like connect.Code.
func TestCatalogueWellFormed(t *testing.T) {
	reasonRE := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	values := commonv1.AppError(0).Descriptor().Values()
	seen := map[string]bool{}
	for i := range values.Len() {
		v := values.Get(i)
		if v.Number() == 0 {
			continue
		}
		opt, _ := proto.GetExtension(v.Options(), commonv1.E_AppError).(*commonv1.AppErrorSpec)
		switch {
		case !reasonRE.MatchString(opt.GetReason()):
			t.Errorf("%s: reason %q", v.Name(), opt.GetReason())
		case string(v.Name()) != "APP_ERROR_"+strings.ToUpper(opt.GetReason()):
			t.Errorf("%s: reason %q does not match the name", v.Name(), opt.GetReason())
		case seen[opt.GetReason()]:
			t.Errorf("%s: reason %q twice", v.Name(), opt.GetReason())
		}
		seen[opt.GetReason()] = true
		if opt.GetCode() == commonv1.Code_CODE_UNSPECIFIED {
			t.Errorf("%s: no code", v.Name())
		}
		if _, ok := Lookup(commonv1.AppError(v.Number())); !ok {
			t.Errorf("%s: not in Lookup", v.Name())
		}
	}
	if len(All()) != values.Len()-1 {
		t.Errorf("All has %d entries, the enum %d values", len(All()), values.Len()-1)
	}
	codes := commonv1.Code(0).Descriptor().Values()
	for i := range codes.Len() {
		n := codes.Get(i).Number()
		if n == 0 {
			continue
		}
		if got, want := protoconv.Short(commonv1.Code(n)), connect.Code(n).String(); got != want {
			t.Errorf("Code %d is %q here, %q in connect", n, got, want)
		}
	}
	if codes.Len() != 17 {
		t.Errorf("Code has %d values, connect 16 + unspecified", codes.Len())
	}
}

// The catalogue as frozen: a released entry keeps its number, reason, code and retryable; an entry
// is never removed. A new entry is added to the golden file with -update, deliberately.
func TestCatalogueGolden(t *testing.T) {
	var lines []string
	for _, s := range All() {
		lines = append(lines, fmt.Sprintf("%d %s %s retryable=%v", s.Code, s.Reason, s.RPC, s.Retryable))
	}
	got := strings.Join(lines, "\n") + "\n"
	b, err := os.ReadFile(golden)
	if err != nil && !*update {
		t.Fatal(err)
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	cur := map[string]bool{}
	for _, l := range lines {
		cur[l] = true
	}
	frozen := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, l := range frozen {
		if !cur[l] {
			t.Errorf("frozen entry %q changed or was removed: codes are only ever added", l)
		}
	}
	for _, l := range lines {
		if !slices.Contains(frozen, l) {
			t.Errorf("new entry %q: add it to %s with go test -update", l, golden)
		}
	}
}

// connectFor is what a Connect code may be for an HTTP status the REST API answers with today.
var connectFor = map[string][]connect.Code{
	"BadRequest":            {connect.CodeInvalidArgument, connect.CodeFailedPrecondition},
	"Unauthorized":          {connect.CodeUnauthenticated},
	"Forbidden":             {connect.CodePermissionDenied},
	"NotFound":              {connect.CodeNotFound, connect.CodeFailedPrecondition},
	"MethodNotAllowed":      {connect.CodeUnimplemented},
	"Conflict":              {connect.CodeAlreadyExists, connect.CodeAborted, connect.CodeFailedPrecondition, connect.CodeResourceExhausted},
	"Gone":                  {connect.CodeFailedPrecondition, connect.CodeNotFound},
	"RequestEntityTooLarge": {connect.CodeResourceExhausted, connect.CodeInvalidArgument},
	"UnsupportedMediaType":  {connect.CodeInvalidArgument},
	"UnprocessableEntity":   {connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied},
	"TooManyRequests":       {connect.CodeResourceExhausted},
	"InternalServerError":   {connect.CodeInternal},
	"NotImplemented":        {connect.CodeUnimplemented},
	"BadGateway":            {connect.CodeUnavailable, connect.CodeFailedPrecondition},
	"ServiceUnavailable":    {connect.CodeUnavailable},
	"":                      nil, // not a literal status (499 client_closed, field codes): any code
}

// The golden test of be-Q02: every code the API returns today, found in the source (the 43
// per-module mappers, httpx, the field errors and the chat answers' codes), is in the catalogue,
// with a Connect code that fits the HTTP status it is returned with now.
func TestCatalogueCoversAPICodes(t *testing.T) {
	root := repoRoot(t)
	codes, unknown := scanAPICodes(t, root)
	for _, at := range unknown {
		t.Errorf("%s: a problem code that is not a literal: make it one or teach scanAPICodes (dynamicCodes) about it", at)
	}
	if len(codes) < 250 {
		t.Fatalf("found only %d code sites: the scanner lost the mappers", len(codes))
	}
	statuses := map[string][]string{}
	for _, c := range codes {
		if !slices.Contains(statuses[c.Code], c.Status) {
			statuses[c.Code] = append(statuses[c.Code], c.Status)
		}
	}
	// The codes a chat answer fails or stops with (agent.Code*), shown to the person like problem
	// codes and the future Chat stream's errors.
	for _, c := range stringConsts(t, filepath.Join(root, "internal/agent"), "Code") {
		if _, ok := statuses[c]; !ok {
			statuses[c] = []string{""}
		}
	}
	for _, c := range agentCodes {
		if _, ok := statuses[c]; !ok {
			statuses[c] = []string{""}
		}
	}
	for code, sts := range statuses {
		s, ok := ByReason(code)
		if !ok {
			t.Errorf("code %q (HTTP %v) is not in the AppError catalogue (proto/lifeholder/common/v1/errors.proto)", code, sts)
			continue
		}
		fits := false
		for _, st := range sts {
			allowed, known := connectFor[st]
			if !known {
				t.Errorf("code %q: HTTP status %s has no Connect mapping in connectFor", code, st)
			}
			fits = fits || allowed == nil || slices.Contains(allowed, s.RPC)
		}
		if !fits {
			t.Errorf("code %q is %s in the catalogue, but the API answers it with HTTP %v", code, s.RPC, sts)
		}
	}
	t.Logf("%d codes in the API, %d in the catalogue", len(statuses), len(All()))
}

func TestDetail(t *testing.T) {
	d := Detail(commonv1.AppError_APP_ERROR_RATE_LIMITED, map[string]string{"retry_after": "30"}, "")
	if d.GetReason() != "rate_limited" || !d.GetRetryable() || d.GetParams()["retry_after"] != "30" {
		t.Errorf("Detail = %v", d)
	}
	if s, ok := ByReason("not_found"); !ok || s.RPC != connect.CodeNotFound || s.Code != commonv1.AppError_APP_ERROR_NOT_FOUND {
		t.Errorf("ByReason(not_found) = %+v, %v", s, ok)
	}
	if _, ok := ByReason("nope"); ok {
		t.Error("ByReason(nope) found")
	}
	defer func() {
		if recover() == nil {
			t.Error("Detail of an unknown code did not panic")
		}
	}()
	Detail(commonv1.AppError(100000), nil, "")
}

func TestFieldErrorUnder(t *testing.T) {
	err := Under("price", Field("amount", "string.pattern", "must be a decimal"))
	fe, ok := err.(*FieldError)
	if !ok || fe.Field != "price.amount" || fe.RuleID != "string.pattern" {
		t.Fatalf("Under = %#v", err)
	}
	if got := Under("price", Field("", "required", "missing")).(*FieldError).Field; got != "price" {
		t.Errorf("Under of a whole-message error = %q", got)
	}
	plain := fmt.Errorf("boom")
	if Under("price", plain) != plain {
		t.Error("Under changed a non-field error")
	}
	if !strings.Contains(err.Error(), "price.amount") {
		t.Errorf("Error() = %q", err.Error())
	}
}
