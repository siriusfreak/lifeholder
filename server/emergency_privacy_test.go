package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/finance"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type emNopPublisher struct{}

func (emNopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type emNopTasks struct{}

func (emNopTasks) CreateTask(context.Context, scope.Scope, tasksport.NewTask) (uuid.UUID, bool, error) {
	return uuid.New(), true, nil
}
func (emNopTasks) CloseTask(context.Context, scope.Scope, string) (bool, error) { return false, nil }

// TestEmergencyOverFinance runs the binder over finance's real accounts under RLS: the spouse is
// never offered the owner's private account, a candidate carries only the IBAN's last four
// characters, and the spouse's binder shows the owner's account only once the owner marked it.
func TestEmergencyOverFinance(t *testing.T) {
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	ctx := context.Background()
	A, B := hh.A, hh.B
	acct := func(s scope.Scope, vis scope.Visibility, name, iban string) uuid.UUID {
		id := uuid.New()
		db.MustExec(t, s, `INSERT INTO accounts (id, owner_id, household_id, visibility, source, name, bank_name, iban)
			VALUES ($1, $2, $3, $4, 'file', $5, 'Sparkasse', $6)`, id, s.UserID, hh.ID, string(vis), name, iban)
		return id
	}
	marked := acct(A, scope.Private, "Annas Girokonto", "DE89370400440532013000")
	acct(A, scope.Private, "Annas Notgroschen", "DE02120300000000202051")
	acct(A, scope.Household, "Gemeinschaftskonto", "DE02500105170137075030")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	fin := finance.NewService(db, emNopPublisher{}, nil, clock.System{}, finance.Importers{}, finance.ServiceConfig{}, logger)
	src := emergencyAccounts{fin: fin}

	cb, err := src.Candidates(ctx, B)
	if err != nil {
		t.Fatal(err)
	}
	if len(cb) != 1 || cb[0].Title != "Gemeinschaftskonto" || !cb[0].Shared {
		t.Fatalf("B's candidates %+v", cb)
	}
	ca, err := src.Candidates(ctx, A)
	if err != nil || len(ca) != 3 {
		t.Fatalf("A's candidates %+v %v", ca, err)
	}
	for _, c := range ca {
		for _, f := range c.Fields {
			if strings.Contains(f.Value, "0532013000") || strings.Contains(f.Value, "DE89") {
				t.Errorf("full IBAN in %+v", f)
			}
		}
	}

	m, err := emergency.New(emergency.Deps{DB: db, Publisher: emNopPublisher{}, Jobs: &jobs.Deferred{}, Tasks: emNopTasks{},
		Sources: []emergency.Source{src}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	svc := m.Service()
	if _, err := svc.AddItem(ctx, A, emergency.ItemInput{SourceKey: emergency.SourceKey(emergency.PrefixAccount, marked.String()),
		Location: "Ordner Bank"}); err != nil {
		t.Fatal(err)
	}
	b, err := svc.Binder(ctx, B, "de", emergency.WhoseAll)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := emergency.WriteBinderHTML(&buf, b); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if !strings.Contains(html, "Annas Girokonto") || !strings.Contains(html, "…3000") || !strings.Contains(html, "Ordner Bank") {
		t.Error("B's binder misses the marked account")
	}
	if strings.Contains(html, "Notgroschen") || b.Count != 1 {
		t.Error("B's binder shows an unmarked account")
	}
}

// TestEmergencyDocumentsBeyondMail: mail documents never use up the document index. With more
// mail-imported documents of a type than one page holds, an older uploaded one is still offered, and
// no mail document ever is.
func TestEmergencyDocumentsBeyondMail(t *testing.T) {
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	ctx := context.Background()
	A := hh.A
	doc := func(source, title string, created time.Time) uuid.UUID {
		id := uuid.New()
		sum := sha256.Sum256([]byte(id.String()))
		db.MustExec(t, A, `INSERT INTO documents (id, owner_id, household_id, visibility, blob_key, sha256, mime_type,
				size_bytes, title, source, status, doc_type, extracted, created_at)
			VALUES ($1, $2, $3, 'private', gen_random_uuid(), $4, 'application/pdf', 1, $5, $6, 'extracted', 'insurance',
				'{}'::jsonb, $7)`, id, A.UserID, hh.ID, sum[:], title, source, created)
		return id
	}
	old := doc("upload", "Haftpflicht-Police 2019", time.Date(2019, 3, 1, 9, 0, 0, 0, time.UTC))
	for i := range documents.MaxLimit + 20 {
		doc("gmail", fmt.Sprintf("Mail-Rechnung %d", i), time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Hour))
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	docs := documents.NewService(db, nil, emNopPublisher{}, &jobs.Deferred{}, documents.ServiceConfig{}, logger)
	cs, err := emergencyDocuments{docs: docs}.Candidates(ctx, A)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].SourceKey != emergency.SourceKey(emergency.PrefixDocument, old.String()) {
		t.Fatalf("candidates %d %+v", len(cs), cs)
	}
}
