package permits

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool/toolconfirmation"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1/permitsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// permits_deadlines over the real AgentServer: each spouse reads when the personal documents their
// «Личные документы» shows run out, soonest first: their own, and what the other shares without
// the person it is filed under; a title read from a mail attachment (or from a document the
// caller cannot see) is the mailbox's text, kept back from a token without mail access.

type permitToolCtx struct {
	agent.ToolContext
	ctx context.Context
}

func (c permitToolCtx) Deadline() (time.Time, bool)                        { return c.ctx.Deadline() }
func (c permitToolCtx) Done() <-chan struct{}                              { return c.ctx.Done() }
func (c permitToolCtx) Err() error                                         { return c.ctx.Err() }
func (c permitToolCtx) Value(k any) any                                    { return c.ctx.Value(k) }
func (permitToolCtx) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

func deadlines(t *testing.T, f *fixture, s scope.Scope, mail bool, args map[string]any) map[string]any {
	t.Helper()
	srvs, err := rpc.New(rpc.Config{Logger: discard, AgentScopes: lhtools.ScopesFor})
	if err != nil {
		t.Fatal(err)
	}
	permitsv1connect.RegisterPermitsAgentServiceHandler(srvs.Agent, &AgentServer{svc: f.svc})
	built, err := lhtools.Tools(srvs.AgentClient())
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range built {
		if tl.Name() != "permits_deadlines" {
			continue
		}
		ctx := agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: uuid.NewString(), Mail: mail})
		out, err := tl.Build(s).(interface {
			Run(ctx agent.ToolContext, args any) (map[string]any, error)
		}).Run(permitToolCtx{ctx: ctx}, args)
		if err != nil {
			t.Fatalf("permits_deadlines: %v", err)
		}
		return out
	}
	t.Fatal("permits_deadlines is not generated")
	return nil
}

// fromDocument marks a personal document as read from the document src of the given source.
func (f *fixture) fromDocument(t *testing.T, s scope.Scope, id uuid.UUID, source string) {
	t.Helper()
	src := f.seedDocument(t, s)
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `UPDATE documents SET source = $2 WHERE id = $1`, src, source); err != nil {
			return err
		}
		_, err := tx.Exec(context.Background(), `UPDATE permit_documents SET source = 'document', document_id = $2,
			doc_key = encode(sha256($3::bytea), 'hex') WHERE id = $1`, id, src, src.String())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func deadlineRefs(out map[string]any) []string {
	var rs []string
	for _, x := range out["deadlines"].([]any) {
		rs = append(rs, x.(map[string]any)["ref"].(string))
	}
	return rs
}

func TestPermitsDeadlinesFollowScopeAndSources(t *testing.T) {
	f := newFixture(t, at(2026, 11, 21))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	oa, _ := f.svc.Overview(ctx, a)
	ob, _ := f.svc.Overview(ctx, b)
	aSelf, bSelf := selfHolder(t, oa), selfHolder(t, ob)
	add := func(s scope.Scope, h uuid.UUID, in DocumentInput) uuid.UUID {
		in.HolderID = h
		d, err := f.svc.AddDocument(ctx, s, in)
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	// Anna: a residence title from her mail running out in March, a passport from a scan in 2027,
	// a driving licence far off, a PIN letter without end; Boris: a private passport and a
	// shared ID card.
	title := add(a, aSelf.ID, DocumentInput{Kind: KindBlueCard, Title: "Blaue Karte EU", ExpiresOn: dp(2027, 3, 1),
		TitleValidUntil: dp(2027, 3, 1)})
	f.fromDocument(t, a, title, "gmail")
	pass := add(a, aSelf.ID, DocumentInput{Kind: KindPassport, Title: "Reisepass", Country: "deu", ExpiresOn: dp(2027, 8, 1)})
	f.fromDocument(t, a, pass, "upload")
	far := add(a, aSelf.ID, DocumentInput{Kind: KindDrivingLicence, ExpiresOn: dp(2035, 1, 1)})
	add(a, aSelf.ID, DocumentInput{Kind: KindPINLetter, Title: "PIN-Brief"})
	bPass := add(b, bSelf.ID, DocumentInput{Kind: KindPassport, Title: "Pass Boris", ExpiresOn: dp(2026, 12, 15)})
	bID := add(b, bSelf.ID, DocumentInput{Kind: KindIDCard, Title: "Ausweis Boris", ExpiresOn: dp(2027, 1, 10)})
	if _, err := f.svc.SetVisibility(ctx, b, bID, scope.Household); err != nil {
		t.Fatal(err)
	}
	ref := func(id uuid.UUID) string { return SubjectDocument + ":" + id.String() }

	all := deadlines(t, f, a, true, map[string]any{})
	if got, want := deadlineRefs(all), []string{ref(bID), ref(title), ref(pass)}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Anna's deadlines = %v, want %v", got, want)
	}
	if all["today"] != "2026-11-21" || all["without_end"] != float64(1) {
		t.Fatalf("Anna = %v", all)
	}
	rows := all["deadlines"].([]any)
	bv := rows[0].(map[string]any)
	if bv["mine"] == true || bv["shared"] != true || bv["holder"] != nil || bv["kind"] != "id_card" {
		t.Fatalf("Boris's shared card for Anna = %v", bv)
	}
	tv := rows[1].(map[string]any)
	if tv["valid_until"] != "2027-03-01" || tv["renew_by"] != "2027-01-04" || tv["days_left"] != float64(100) ||
		tv["title"].(map[string]any)["source"] != "mail" || tv["holder"].(map[string]any)["source"] != "mail" || tv["kind"] != "blue_card" {
		t.Fatalf("Anna's title = %v", tv)
	}
	if pv := rows[2].(map[string]any); pv["title"].(map[string]any)["source"] != "scan" || pv["renew_by"] != "2027-02-01" {
		t.Fatalf("Anna's passport = %v", pv)
	}
	if got := deadlineRefs(deadlines(t, f, a, true, map[string]any{"within_days": 3650})); len(got) != 4 || got[3] != ref(far) {
		t.Fatalf("far horizon = %v", got)
	}
	if got := deadlineRefs(deadlines(t, f, a, true, map[string]any{"whose": "mine"})); len(got) != 2 {
		t.Fatalf("Anna mine = %v", got)
	}
	_, env := agenttools.Sealer{Sources: agenttools.SourceTable{"permits_deadlines": {Untrusted: []string{agenttools.SourceScan}}}}.
		Seal("permits_deadlines", all, a.UserID)
	if !env.Marks().Mail {
		t.Fatalf("envelope = %+v", env)
	}

	// A token without mail access: the title from the mail is there without its text.
	noMail := deadlines(t, f, a, false, map[string]any{"whose": "mine"})
	raw, _ := json.Marshal(noMail)
	if strings.Contains(string(raw), "Blaue Karte") || !strings.Contains(string(raw), "Reisepass") {
		t.Fatalf("no-mail = %s", raw)
	}

	// Boris: his own, never Anna's private documents; his passport is due.
	bAll := deadlines(t, f, b, true, map[string]any{})
	if got := deadlineRefs(bAll); strings.Join(got, ",") != ref(bPass)+","+ref(bID) {
		t.Fatalf("Boris's deadlines = %v", got)
	}
	raw, _ = json.Marshal(bAll)
	for _, secret := range []string{title.String(), pass.String(), "Blaue Karte", "Reisepass"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("Boris sees %q: %s", secret, raw)
		}
	}
	if bAll["deadlines"].([]any)[0].(map[string]any)["state"] != "expiring" {
		t.Fatalf("Boris's passport = %v", bAll["deadlines"].([]any)[0])
	}
}
