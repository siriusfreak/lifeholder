package mail

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestActionAllowlist(t *testing.T) {
	reg, err := actions.NewRegistry(LabelAction{}, ArchiveAction{})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	tests := []struct {
		name   string
		kind   string
		params string
		ok     bool
	}{
		{"add an lh label", ActionLabel, `{"email_id":"` + id + `","add":["lh/receipt"]}`, true},
		{"nested lh label", ActionLabel, `{"email_id":"` + id + `","add":["lh/tax/2026"],"remove":["lh/todo"]}`, true},
		{"system label", ActionLabel, `{"email_id":"` + id + `","remove":["INBOX"]}`, false},
		{"trash via labels", ActionLabel, `{"email_id":"` + id + `","add":["TRASH"]}`, false},
		{"user label", ActionLabel, `{"email_id":"` + id + `","add":["Label_12"]}`, false},
		{"lh prefix only", ActionLabel, `{"email_id":"` + id + `","add":["lh/"]}`, false},
		{"upper case", ActionLabel, `{"email_id":"` + id + `","add":["lh/Receipt"]}`, false},
		{"unknown field", ActionLabel, `{"email_id":"` + id + `","add":["lh/x"],"send":true}`, false},
		{"not an id", ActionLabel, `{"email_id":"x","add":["lh/x"]}`, false},
		{"archive", ActionArchive, `{"email_id":"` + id + `"}`, true},
		{"archive with labels", ActionArchive, `{"email_id":"` + id + `","add":["lh/x"]}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := reg.ValidateParams(tc.kind, json.RawMessage(tc.params))
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
	// The code checks the allowlist too, independent of the schema.
	for _, p := range []LabelParams{
		{EmailID: uuid.New()},
		{EmailID: uuid.New(), Add: []string{"INBOX"}},
		{EmailID: uuid.New(), Remove: []string{"lh/ok", "SPAM"}},
	} {
		if err := checkLabelParams(p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	// A direct Execute with a forged params object never reaches Gmail.
	_, err = LabelAction{}.Execute(context.Background(), actions.Run{Params: json.RawMessage(`{"email_id":"` + id + `","add":["SENT"]}`)})
	if !errors.Is(err, ErrLabelNotAllowed) {
		t.Fatalf("forged params: %v", err)
	}
}

func TestGmailActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	f.google.addMessage("e001", t0, []string{"INBOX", "CATEGORY_UPDATES"}, rawMail("a@shop.example", "x", "y"))
	email := f.ingest(t, f.hh.A, acc, "e001", rawMail("a@shop.example", "x", "y"), "INBOX", "CATEGORY_UPDATES")
	mut := gmailMutator{tokens: f.g, gmail: f.google.open, pub: f.outbox}
	label, archive := LabelAction{m: mut}, ArchiveAction{m: mut}

	run := func(s scope.Scope, fn func(actions.Run) error, params any) error {
		raw, _ := json.Marshal(params)
		return f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return fn(actions.Run{ProposalID: uuid.New(), Scope: s, Params: raw, Tx: tx})
		})
	}
	labelsOf := func() []string {
		e, err := f.svc.GetEmail(ctx, f.hh.A, email)
		if err != nil {
			t.Fatal(err)
		}
		return e.Labels
	}

	var result json.RawMessage
	lp := LabelParams{EmailID: email, Add: []string{"lh/receipt"}}
	if err := run(f.hh.A, func(r actions.Run) error {
		var err error
		result, err = label.Execute(ctx, r)
		return err
	}, lp); err != nil {
		t.Fatal(err)
	}
	if len(f.google.labels) != 1 || f.google.labels[0].Name != "lh/receipt" {
		t.Fatalf("label not created: %+v", f.google.labels)
	}
	lid := f.google.labels[0].ID
	if got := labelsOf(); !slices.Contains(got, lid) {
		t.Fatalf("labels = %v", got)
	}
	if got := f.eventKinds(t, f.hh.A); !slices.Contains(got, KindEmailUpdated) {
		t.Fatalf("no update notice: %v", got)
	}
	var res modifyResult
	_ = json.Unmarshal(result, &res)
	if !slices.Equal(res.Added, []string{lid}) || len(res.Removed) != 0 || res.GmailID != "e001" {
		t.Fatalf("result = %+v", res)
	}
	if err := run(f.hh.A, func(r actions.Run) error { return label.Revert(ctx, r, result) }, lp); err != nil {
		t.Fatal(err)
	}
	if got := labelsOf(); slices.Contains(got, lid) {
		t.Fatalf("revert left the label: %v", got)
	}

	ap := ArchiveParams{EmailID: email}
	if err := run(f.hh.A, func(r actions.Run) error {
		var err error
		result, err = archive.Execute(ctx, r)
		return err
	}, ap); err != nil {
		t.Fatal(err)
	}
	if got := labelsOf(); slices.Contains(got, "INBOX") {
		t.Fatalf("still in inbox: %v", got)
	}
	if err := run(f.hh.A, func(r actions.Run) error { return archive.Revert(ctx, r, result) }, ap); err != nil {
		t.Fatal(err)
	}
	if got := labelsOf(); !slices.Contains(got, "INBOX") {
		t.Fatalf("revert did not unarchive: %v", got)
	}

	// The spouse's run cannot reach the owner's mailbox.
	calls := len(f.google.modifies)
	err := run(f.hh.B, func(r actions.Run) error { _, err := archive.Execute(ctx, r); return err }, ap)
	if !errors.Is(err, ErrNotFound) || len(f.google.modifies) != calls {
		t.Fatalf("spouse archive: %v modifies %d→%d", err, calls, len(f.google.modifies))
	}
}

// fakeProposer records proposals like actions.Proposals would.
type fakeProposer struct {
	proposed []actions.NewProposal
	approved []uuid.UUID
}

func (p *fakeProposer) Propose(_ context.Context, _ scope.Scope, in actions.NewProposal) (actions.Proposal, error) {
	p.proposed = append(p.proposed, in)
	return actions.Proposal{ID: uuid.New(), Kind: in.Kind, Params: in.Params, Status: actions.StatusProposed}, nil
}

func (p *fakeProposer) Approve(_ context.Context, _ scope.Scope, id uuid.UUID) (actions.Proposal, error) {
	p.approved = append(p.approved, id)
	return actions.Proposal{ID: id, Kind: ActionArchive, Status: actions.StatusApproved}, nil
}

func (p *fakeProposer) RequestRevert(context.Context, scope.Scope, uuid.UUID) error { return nil }

func TestRequestAction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	prop := &fakeProposer{}
	svc := NewService(f.db, f.outbox, f.jobs, prop, f.clock.Now)
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	email := f.ingest(t, f.hh.A, acc, "f001", rawMail("a@shop.example", "x", "y"), "INBOX")

	a, err := svc.RequestAction(ctx, f.hh.A, email, ActionRequest{Kind: ActionArchive, Approve: true})
	if err != nil || a.Status != string(actions.StatusApproved) || len(prop.approved) != 1 {
		t.Fatalf("archive: %+v %v", a, err)
	}
	if p := prop.proposed[0]; p.Kind != ActionArchive || p.Origin != actions.OriginChat || p.Visibility != scope.Private ||
		string(p.Params) != `{"email_id":"`+email.String()+`"}` {
		t.Fatalf("proposal = %+v", p)
	}
	if _, err := svc.RequestAction(ctx, f.hh.A, email, ActionRequest{Kind: ActionLabel, Add: []string{"lh/receipt"}}); err != nil ||
		len(prop.approved) != 1 {
		t.Fatalf("label proposal: %v", err)
	}
	for name, tc := range map[string]struct {
		s    scope.Scope
		r    ActionRequest
		want error
	}{
		"system label":       {f.hh.A, ActionRequest{Kind: ActionLabel, Add: []string{"STARRED"}}, ErrLabelNotAllowed},
		"no label":           {f.hh.A, ActionRequest{Kind: ActionLabel}, ErrInvalid},
		"unknown action":     {f.hh.A, ActionRequest{Kind: "gmail.send"}, ErrInvalid},
		"the spouse's email": {f.hh.B, ActionRequest{Kind: ActionArchive}, ErrNotFound},
	} {
		if _, err := svc.RequestAction(ctx, tc.s, email, tc.r); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if len(prop.proposed) != 2 {
		t.Fatalf("refused requests reached the proposer: %d", len(prop.proposed))
	}
}
