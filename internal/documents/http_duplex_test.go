package documents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func runApply(t *testing.T, f *duplexFixture, w *DuplexApplyWorker, args DuplexApplyArgs, s scope.Scope) error {
	t.Helper()
	args.ScopedArgs = jobs.Scoped(s)
	_, err := jobstest.Run(t, f.db, w, args, nil)
	return err
}

// duplexHTTP serves the real service in s's scope.
func (f *duplexFixture) duplexHTTP(t *testing.T, s scope.Scope, method, target, body string) (int, map[string]any) {
	t.Helper()
	h := newHTTP(f.svc, s, 20<<20)
	var r *http.Request
	if method == http.MethodGet {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = unsafeReq(method, target, strings.NewReader(body), "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func code(m map[string]any) string {
	s, _ := m["code"].(string)
	return s
}

func TestHTTPDuplex(t *testing.T) {
	f := newDuplexFixture(t)
	s := f.hh.A
	st := newStack(5, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	f.pages(t, s, fronts.ID)
	f.pages(t, s, backs.ID)

	// Detect on request: 202.
	if c, _ := f.duplexHTTP(t, s, "POST", "/api/documents/"+backs.ID.String()+"/duplex/detect", ""); c != 202 {
		t.Fatalf("detect = %d", c)
	}
	f.detect(t, s, backs.ID)
	c, list := f.duplexHTTP(t, s, "GET", "/api/documents/duplex", "")
	items, _ := list["items"].([]any)
	if c != 200 || len(items) != 1 {
		t.Fatalf("list = %d %v", c, list)
	}
	pair := items[0].(map[string]any)
	pid := pair["id"].(string)
	if pair["order"] != "reversed" || len(pair["sequence"].([]any)) != 5 || pair["fronts"].(map[string]any)["filename"] != scanName(0) {
		t.Fatalf("pair = %v", pair)
	}
	// The spouse: no pairs, no merge.
	if c, l := f.duplexHTTP(t, f.hh.B, "GET", "/api/documents/duplex", ""); c != 200 || len(l["items"].([]any)) != 0 {
		t.Fatalf("spouse list = %d %v", c, l)
	}
	if c, b := f.duplexHTTP(t, f.hh.B, "POST", "/api/documents/duplex/accept/"+pid, `{"order":"reversed"}`); c != 404 {
		t.Fatalf("spouse accept = %d %v", c, b)
	}
	// The document shows its pair to the owner only.
	if c, d := f.duplexHTTP(t, s, "GET", "/api/documents/"+fronts.ID.String(), ""); c != 200 || d["duplex"].(map[string]any)["role"] != "fronts" {
		t.Fatalf("fronts duplex = %v", d["duplex"])
	}
	if _, d := f.duplexHTTP(t, f.hh.B, "GET", "/api/documents/"+fronts.ID.String(), ""); d["duplex"] != nil {
		t.Fatal("the spouse sees the pair")
	}
	// Bad input and a stale file.
	if c, _ := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/accept/"+pid, `{"order":"sideways"}`); c != 400 {
		t.Fatalf("bad order = %d", c)
	}
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/accept/"+pid,
		fmt.Sprintf(`{"order":"reversed","fronts_sha256":"%064x"}`, 7)); c != 409 || code(b) != "stale" {
		t.Fatalf("stale = %d %v", c, b)
	}
	body := fmt.Sprintf(`{"order":"reversed","drop_backs":[2],"fronts_sha256":"%x","backs_sha256":"%x"}`, fronts.SHA256, backs.SHA256)
	c, merged := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/accept/"+pid, body)
	if c != 201 || merged["page_count"].(float64) != 5 {
		t.Fatalf("accept = %d %v", c, merged)
	}
	if c, again := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/accept/"+pid, body); c != 200 || again["id"] != merged["id"] {
		t.Fatalf("accept again = %d", c)
	}
	// A merged source refuses page work; the pair cannot be dismissed any more.
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/"+backs.ID.String()+"/merge", fmt.Sprintf(`{"other_id":%q}`, fronts.ID)); c != 409 || code(b) != "retired" {
		t.Fatalf("merge retired = %d %v", c, b)
	}
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/dismiss/"+pid, ""); c != 409 || code(b) != "pair_state" {
		t.Fatalf("dismiss merged = %d %v", c, b)
	}
	// A pair of an already paired document.
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/duplex",
		fmt.Sprintf(`{"fronts_id":%q,"backs_id":%q}`, merged["id"], uuid.New())); c != 404 && c != 409 {
		t.Fatalf("create with unknown = %d %v", c, b)
	}
	c, undo := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/undo/"+pid, "")
	if c != 200 || len(undo["items"].([]any)) != 2 {
		t.Fatalf("undo = %d %v", c, undo)
	}
	// By hand again (a manual pair reopens the undone one).
	c, made := f.duplexHTTP(t, s, "POST", "/api/documents/duplex", fmt.Sprintf(`{"fronts_id":%q,"backs_id":%q}`, fronts.ID, backs.ID))
	if c != 201 || made["state"] != "proposed" || made["origin"] != "manual" {
		t.Fatalf("manual = %d %v", c, made)
	}
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/dismiss/"+pid, ""); c != 200 || b["state"] != "dismissed" {
		t.Fatalf("dismiss = %d %v", c, b)
	}

	// Scan profile: defaults, validation, auto-merge not ready.
	c, prof := f.duplexHTTP(t, s, "GET", "/api/documents/scan-profile", "")
	if c != 200 || prof["window_s"].(float64) != 600 || prof["order_prior"] != "reversed" || prof["accepted"].(float64) != 1 {
		t.Fatalf("profile = %d %v", c, prof)
	}
	good := `{"enabled":true,"sources":["drive","upload"],"filename_pattern":"^scan_(\\d{14})\\.pdf$","ts_layout":"20060102150405",
		"window_s":300,"created_window_s":900,"order_prior":"same","auto_merge":false}`
	if c, p := f.duplexHTTP(t, s, "PUT", "/api/documents/scan-profile", good); c != 200 || p["window_s"].(float64) != 300 || p["stored"] != true {
		t.Fatalf("put = %d %v", c, p)
	}
	if c, _ := f.duplexHTTP(t, s, "PUT", "/api/documents/scan-profile", strings.Replace(good, `"^scan_(\\d{14})\\.pdf$"`, `"(["`, 1)); c != 400 {
		t.Fatalf("bad pattern = %d", c)
	}
	if c, _ := f.duplexHTTP(t, s, "PUT", "/api/documents/scan-profile", strings.Replace(good, `"auto_merge":false`, `"auto_merge":true`, 1)); c != 400 {
		t.Fatalf("early auto-merge = %d", c)
	}
	if c, p := f.duplexHTTP(t, f.hh.B, "GET", "/api/documents/scan-profile", ""); c != 200 || p["stored"] != false {
		t.Fatal("the spouse sees the profile")
	}
}

func TestDuplexHasPartsHTTP(t *testing.T) {
	f := newDuplexFixture(t)
	s := f.hh.A
	ctx := context.Background()
	st := newStack(6, true, false)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Private)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Private)
	p, err := f.svc.CreateDuplex(ctx, s, fronts.ID, backs.ID, OriginManual)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: p.Order, DropBacks: p.DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptPages(ctx, s, m.ID, PagePlan{Parts: []PagePart{{Pages: []int{1}}, {Pages: []int{2, 3}}}}); err != nil {
		t.Fatal(err)
	}
	if c, b := f.duplexHTTP(t, s, "POST", "/api/documents/duplex/undo/"+p.ID.String(), ""); c != 409 || code(b) != "has_parts" {
		t.Fatalf("undo = %d %v", c, b)
	}
}

// recordingProposals is the agent's proposal port.
type recordingProposals struct{ got []agenttools.Proposal }

func (r *recordingProposals) Propose(_ context.Context, _ scope.Scope, p agenttools.Proposal) (uuid.UUID, error) {
	r.got = append(r.got, p)
	return uuid.New(), nil
}

func TestDuplexAgent(t *testing.T) {
	f := newDuplexFixture(t)
	s := f.hh.A
	ctx := context.Background()
	st := newStack(7, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	f.pages(t, s, fronts.ID)
	f.pages(t, s, backs.ID)

	props := &recordingProposals{}
	find, err := NewFindDuplexTool(f.svc)
	if err != nil {
		t.Fatal(err)
	}
	propose, err := NewProposeDuplexTool(f.svc, props)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agenttools.NewRegistry(find, propose); err != nil {
		t.Fatalf("registry: %v", err)
	}
	if find.Mutating() || !propose.Mutating() {
		t.Fatal("tool kinds")
	}
	reg, err := actions.NewRegistry(NewDuplexMergeAction(f.svc))
	if err != nil {
		t.Fatal(err)
	}
	_ = reg

	a := NewDuplexMergeAction(f.svc)
	proposal := uuid.New()
	params, _ := json.Marshal(DuplexMergeParams{FrontsID: fronts.ID.String(), BacksID: backs.ID.String()})
	var res1, res2 json.RawMessage
	for _, dst := range []*json.RawMessage{&res1, &res2} {
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			*dst, err = a.Execute(ctx, actions.Run{ProposalID: proposal, Scope: s, Params: params, Tx: tx})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if string(res1) != string(res2) {
		t.Fatalf("execute is not idempotent: %s vs %s", res1, res2)
	}
	var r DuplexMergeResult
	_ = json.Unmarshal(res1, &r)
	applies := 0
	for _, x := range f.jobs.args {
		if ap, ok := x.(DuplexApplyArgs); ok && ap.PairID == r.PairID && !ap.Undo {
			applies++
		}
	}
	if applies == 0 {
		t.Fatal("no merge job queued")
	}
	// The job merges; a second run of it is a no-op.
	w := &DuplexApplyWorker{svc: f.svc}
	for range 2 {
		if err := runApply(t, f, w, DuplexApplyArgs{PairID: r.PairID, ProposalID: proposal}, s); err != nil {
			t.Fatal(err)
		}
	}
	p, _ := f.svc.DuplexPairOf(ctx, s, r.PairID)
	if p.State != PairMerged || p.Origin != OriginAgent {
		t.Fatalf("pair after the job = %+v", p)
	}
	// An approved agent proposal was not reviewed for its order: it does not teach the profile.
	if prof, _ := f.svc.ScanProfileOf(ctx, s); prof.Accepted != 0 || prof.Flipped != 0 {
		t.Fatalf("profile counters after an agent merge = %+v", prof)
	}
	// Revert queues the undo.
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return a.Revert(ctx, actions.Run{ProposalID: proposal, Scope: s, Tx: tx}, res1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := runApply(t, f, w, DuplexApplyArgs{PairID: r.PairID, ProposalID: proposal, Undo: true}, s); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, r.PairID); p.State != PairUndone {
		t.Fatalf("after revert: %s", p.State)
	}
	if desc := describeDuplex("ru", "a.pdf", "b.pdf", 3, OrderReversed); !strings.Contains(desc, "a.pdf") || !strings.Contains(desc, "обратном") {
		t.Fatal(desc)
	}
}

// The approved agent proposal against the owner and its own pending job: a revert before the job
// ran cancels the merge, a merge the owner made is never undone by the revert, and a stale pair
// is reopened with its fields computed afresh.
func TestDuplexAgentRevertAndReopen(t *testing.T) {
	f := newDuplexFixture(t)
	s := f.hh.A
	ctx := context.Background()
	a := NewDuplexMergeAction(f.svc)
	w := &DuplexApplyWorker{svc: f.svc}
	execute := func(fronts, backs Document, proposal uuid.UUID) DuplexMergeResult {
		t.Helper()
		params, _ := json.Marshal(DuplexMergeParams{FrontsID: fronts.ID.String(), BacksID: backs.ID.String()})
		var raw json.RawMessage
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			raw, err = a.Execute(ctx, actions.Run{ProposalID: proposal, Scope: s, Params: params, Tx: tx})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var r DuplexMergeResult
		_ = json.Unmarshal(raw, &r)
		return r
	}
	revert := func(r DuplexMergeResult, proposal uuid.UUID) {
		t.Helper()
		raw, _ := json.Marshal(r)
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return a.Revert(ctx, actions.Run{ProposalID: proposal, Scope: s, Tx: tx}, raw)
		}); err != nil {
			t.Fatal(err)
		}
	}
	undoQueued := func(pair uuid.UUID) bool {
		f.jobs.mu.Lock()
		defer f.jobs.mu.Unlock()
		for _, x := range f.jobs.args {
			if ap, ok := x.(DuplexApplyArgs); ok && ap.PairID == pair && ap.Undo {
				return true
			}
		}
		return false
	}
	pair := func(seed uint64, at time.Duration) (Document, Document) {
		st := newStack(seed, true, false, true)
		fr := f.scan(t, s, scanName(at), st.frontsPDF(t), scope.Household)
		bk := f.scan(t, s, scanName(at+time.Minute), st.backsPDF(t, true), scope.Household)
		f.pages(t, s, fr.ID)
		f.pages(t, s, bk.ID)
		return fr, bk
	}

	// Reverted before the merge job ran: the pair is dismissed and the job merges nothing.
	fr, bk := pair(21, 0)
	prop := uuid.New()
	r := execute(fr, bk, prop)
	revert(r, prop)
	if err := runApply(t, f, w, DuplexApplyArgs{PairID: r.PairID, ProposalID: prop}, s); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, r.PairID); p.State != PairDismissed || p.MergedID != nil {
		t.Fatalf("reverted before the job: %+v", p)
	}

	// The owner merged by hand before the job: the job is a no-op and the revert leaves the
	// owner's merge alone.
	fr, bk = pair(22, time.Hour)
	prop = uuid.New()
	r = execute(fr, bk, prop)
	if _, _, err := f.svc.MergeDuplex(ctx, s, r.PairID, DuplexPlan{}); err != nil {
		t.Fatal(err)
	}
	if err := runApply(t, f, w, DuplexApplyArgs{PairID: r.PairID, ProposalID: prop}, s); err != nil {
		t.Fatal(err)
	}
	revert(r, prop)
	if undoQueued(r.PairID) {
		t.Fatal("the revert queued the undo of the owner's own merge")
	}

	// A stale pair (its backs turned by hand meanwhile) reopened by an approval: turned and
	// dropped backs are computed from the files now, the old decision is gone.
	fr, bk = pair(23, 2*time.Hour)
	p, err := f.svc.CreateDuplex(ctx, s, fr.ID, bk.ID, OriginManual)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'stale', rotate_backs = '{1,2,3}', drop_backs = '{}',
			pages = 3, pair_score = 99, decided_at = now() WHERE id = $1`, p.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r = execute(fr, bk, uuid.New())
	got, _ := f.svc.DuplexPairOf(ctx, s, r.PairID)
	if got.ID != p.ID || got.State != PairProposed || len(got.RotateBacks) != 0 || fmt.Sprint(got.DropBacks) != fmt.Sprint(p.DropBacks) ||
		got.PairScore == 99 || got.DecidedAt != nil || got.Origin != OriginAgent {
		t.Fatalf("reopened pair = %+v (was %+v)", got, p)
	}
}
