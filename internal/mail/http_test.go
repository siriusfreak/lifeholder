package mail

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeInbox implements InboxUseCases with canned data.
type fakeInbox struct {
	email Email
	xs    []Extraction
	err   error
	got   ActionRequest
	// What the last list or months call was asked for.
	before time.Time
	filter ExtractionFilter
	html   HTMLBody
}

func (f *fakeInbox) ListEmails(_ context.Context, _ scope.Scope, _ View, _ string, before time.Time, _ int) (EmailPage, error) {
	f.before = before
	return EmailPage{Items: []Email{f.email}}, f.err
}
func (f *fakeInbox) EmailMonths(context.Context, scope.Scope, View) ([]MonthCount, error) {
	return []MonthCount{{Month: "2026-11", Count: 4}, {Month: "2026-10", Count: 2}}, f.err
}
func (f *fakeInbox) ExtractionMonths(_ context.Context, _ scope.Scope, xf ExtractionFilter) ([]MonthCount, error) {
	f.filter = xf
	return []MonthCount{{Month: "2026-09", Count: 1}}, f.err
}
func (f *fakeInbox) GetEmail(context.Context, scope.Scope, uuid.UUID) (Email, error) {
	return f.email, f.err
}
func (f *fakeInbox) SetDone(context.Context, scope.Scope, uuid.UUID, bool) (Email, error) {
	return f.email, f.err
}
func (f *fakeInbox) RequestAction(_ context.Context, _ scope.Scope, _ uuid.UUID, r ActionRequest) (ActionRef, error) {
	f.got = r
	params, _ := json.Marshal(LabelParams{EmailID: f.email.ID, Add: r.Add})
	return ActionRef{ID: uuid.New(), Kind: r.Kind, Status: "approved", Params: params, CreatedAt: t0}, f.err
}
func (f *fakeInbox) RevertAction(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeInbox) ListExtractions(_ context.Context, _ scope.Scope, xf ExtractionFilter) (ExtractionPage, error) {
	f.filter = xf
	return ExtractionPage{Items: f.xs}, f.err
}
func (f *fakeInbox) GetExtraction(context.Context, scope.Scope, uuid.UUID) (Extraction, error) {
	return f.xs[0], f.err
}
func (f *fakeInbox) ShareExtraction(context.Context, scope.Scope, uuid.UUID, scope.Visibility) (Extraction, error) {
	return f.xs[0], f.err
}
func (f *fakeInbox) Counts(context.Context, scope.Scope) (Counts, error) {
	return Counts{Triage: 3}, f.err
}
func (f *fakeInbox) SyncNow(context.Context, scope.Scope) error { return f.err }
func (f *fakeInbox) EmailHTML(context.Context, scope.Scope, uuid.UUID, bool) (HTMLBody, error) {
	return f.html, f.err
}

// fakeLinker implements Linker.
type fakeLinker struct {
	acc     Account
	accErr  error
	linkErr error
	missing []port.Capability
	caps    []port.Capability
}

func (l *fakeLinker) Configured() bool { return true }
func (l *fakeLinker) ConnectURL(_ context.Context, _ scope.Scope, caps []port.Capability) (string, error) {
	l.caps = caps
	return "https://accounts.google.example/auth?state=x", nil
}
func (l *fakeLinker) Callback(context.Context, scope.Scope, string, string, string) (LinkResult, error) {
	return LinkResult{Account: l.acc, Missing: l.missing}, l.linkErr
}
func (l *fakeLinker) Status(context.Context, scope.Scope) (Account, error) { return l.acc, l.accErr }
func (l *fakeLinker) Disconnect(context.Context, scope.Scope) error        { return nil }

func serve(t *testing.T, inbox *fakeInbox, link *fakeLinker, s scope.Scope) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), s)))
		})
	}
	Mount(mux, httpx.Chain{withScope}, NewServer(inbox, link, discard), discard)
	return mux
}

func do(mux http.Handler, method, target, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}

func TestHTTPGoogle(t *testing.T) {
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	now := t0
	link := &fakeLinker{acc: Account{ID: uuid.New(), Email: "me@example.com", Status: AccountNeedsReauth,
		Scopes: scopesFor([]port.Capability{port.CapGmail}), SealedRefresh: "v1:k1:secret-nonce:secret-ciphertext",
		BackfillStatus: BackfillDone, LastSyncAt: &now}}
	mux := serve(t, &fakeInbox{}, link, s)

	rec := do(mux, "GET", "/api/google/account", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "v1:") {
		t.Fatalf("account: %d %s", rec.Code, rec.Body)
	}
	var acc struct {
		Linked       bool     `json:"linked"`
		Status       string   `json:"status"`
		Capabilities []string `json:"capabilities"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &acc)
	if !acc.Linked || acc.Status != "needs_reauth" || len(acc.Capabilities) != 1 || acc.Capabilities[0] != "gmail" {
		t.Fatalf("account = %+v", acc)
	}
	link.accErr = ErrNotFound
	if rec := do(mux, "GET", "/api/google/account", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"linked":false`) {
		t.Fatalf("unlinked: %d %s", rec.Code, rec.Body)
	}

	rec = do(mux, "GET", "/api/google/connect?scopes=gmail,calendar", "")
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "https://accounts.google.example/") ||
		len(link.caps) != 2 || link.caps[1] != port.CapCalendar {
		t.Fatalf("connect: %d %v %v", rec.Code, rec.Header(), link.caps)
	}
	if rec := do(mux, "GET", "/api/google/connect?scopes=gmail,photos", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad scope: %d", rec.Code)
	}

	tests := []struct {
		name    string
		err     error
		missing []port.Capability
		want    url.Values
	}{
		{"linked", nil, nil, url.Values{"google": {"linked"}}},
		{"partial", nil, []port.Capability{port.CapDrive}, url.Values{"google": {"partial"}, "missing": {"drive"}}},
		{"other spouse's account", ErrLinkedToOther, nil, url.Values{"google_error": {"linked_to_other"}}},
		{"expired state", ErrStateExpired, nil, url.Values{"google_error": {"state_expired"}}},
		{"tampered state", ErrBadState, nil, url.Values{"google_error": {"bad_state"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			link.linkErr, link.missing = tc.err, tc.missing
			rec := do(mux, "GET", "/api/google/callback?code=c&state=s", "")
			loc, _ := url.Parse(rec.Header().Get("Location"))
			if rec.Code != http.StatusFound || loc.Path != "/settings" || loc.Query().Encode() != tc.want.Encode() {
				t.Fatalf("callback: %d %s", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
}

func TestHTTPInbox(t *testing.T) {
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := uuid.New()
	kind := KindReceipt
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	total, cur := "54.12", "EUR"
	email := Email{ID: uuid.New(), AccountEmail: "me@example.com", GmailID: "18c1", FromName: "REWE", Subject: "eBon",
		InternalAt: t0, Labels: []string{"INBOX"}, Kind: &kind, BodyText: "Summe"}
	shared := Extraction{ID: uuid.New(), OwnerID: spouse, Kind: ExtractReceipt, Merchant: "REWE", Total: &total, Currency: &cur,
		OccurredOn: &day, Visibility: scope.Household, OwnerName: "B",
		Source: &EmailSource{EmailID: uuid.New(), Subject: "leaked?", InternalAt: t0}}
	inbox := &fakeInbox{email: email, xs: []Extraction{shared}}
	mux := serve(t, inbox, &fakeLinker{}, s)

	rec := do(mux, "GET", "/api/mail/emails?view=triage", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"in_inbox":true`) ||
		!strings.Contains(rec.Body.String(), "authuser=me%40example.com#all/18c1") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "GET", "/api/mail/emails?view=spam", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad view: %d", rec.Code)
	}
	// Someone else's shared receipt never carries its source email.
	rec = do(mux, "GET", "/api/mail/extractions?kind=receipt", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "leaked?") || !strings.Contains(rec.Body.String(), `"is_mine":false`) ||
		!strings.Contains(rec.Body.String(), `"occurred_on":"2026-11-18"`) {
		t.Fatalf("extractions: %d %s", rec.Code, rec.Body)
	}
	rec = do(mux, "POST", "/api/mail/emails/"+email.ID.String()+"/actions", `{"kind":"gmail.label","add":["lh/receipt"],"approve":true}`)
	if rec.Code != http.StatusCreated || !inbox.got.Approve || inbox.got.Add[0] != "lh/receipt" ||
		!strings.Contains(rec.Body.String(), `"add":["lh/receipt"]`) {
		t.Fatalf("action: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "POST", "/api/mail/emails/"+email.ID.String()+"/actions", `{"kind":"gmail.send"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("send action: %d", rec.Code)
	}
	for _, tc := range []struct {
		err  error
		code int
	}{{ErrNotFound, 404}, {ErrForbidden, 403}, {ErrLabelNotAllowed, 422}, {ErrInvalid, 400}} {
		inbox.err = tc.err
		if rec := do(mux, "GET", "/api/mail/emails/"+email.ID.String(), ""); rec.Code != tc.code {
			t.Errorf("%v → %d, want %d", tc.err, rec.Code, tc.code)
		}
	}
}

// The month jumper: before reaches the service as a date, the months routes are not taken for an
// email or extraction id, and a bad date or view is a 400.
func TestHTTPMonths(t *testing.T) {
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	inbox := &fakeInbox{email: Email{ID: uuid.New(), InternalAt: t0}}
	mux := serve(t, inbox, &fakeLinker{}, s)

	if rec := do(mux, "GET", "/api/mail/emails?view=all&before=2026-11-01", ""); rec.Code != 200 ||
		!inbox.before.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("before: %d %v", rec.Code, inbox.before)
	}
	if rec := do(mux, "GET", "/api/mail/emails?before=1.11.2026", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad before: %d", rec.Code)
	}
	rec := do(mux, "GET", "/api/mail/emails/months?view=triage", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `{"count":4,"month":"2026-11"}`) {
		t.Fatalf("email months: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "GET", "/api/mail/emails/months?view=spam", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad view: %d", rec.Code)
	}
	rec = do(mux, "GET", "/api/mail/extractions/months?kind=invoice&scope=mine", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"month":"2026-09"`) ||
		inbox.filter.Kind != ExtractInvoice || inbox.filter.Scope != ListMine {
		t.Fatalf("extraction months: %d %s %+v", rec.Code, rec.Body, inbox.filter)
	}
	if rec := do(mux, "GET", "/api/mail/extractions?kind=invoice&before=2026-10-01", ""); rec.Code != 200 ||
		inbox.filter.Before.Format(time.DateOnly) != "2026-10-01" {
		t.Fatalf("extractions before: %d %+v", rec.Code, inbox.filter)
	}
}
