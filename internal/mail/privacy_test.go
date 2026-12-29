package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// seedAccount inserts a google_accounts row for s (sealed value irrelevant here).
func seedAccount(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO google_accounts (owner_id, household_id, visibility, google_sub, email, refresh_token_sealed)
		VALUES ($1, $2, $3, $4, 'x@example.com', 'v1:k:n:c') RETURNING id`, s.UserID, s.HouseholdID, string(v), uuid.NewString()).Scan(&id)
	return id, err
}

func seedEmail(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	var acc uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM google_accounts WHERE owner_id = $1`, s.UserID).Scan(&acc)
	if errors.Is(err, pgx.ErrNoRows) {
		acc, err = seedAccount(ctx, tx, s, scope.Private)
	}
	if err != nil {
		return uuid.Nil, err
	}
	gmailID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO emails (owner_id, household_id, visibility, account_id, gmail_id, thread_id, internal_at)
		VALUES ($1, $2, $3, $4, $5, $5, now()) RETURNING id`, s.UserID, s.HouseholdID, string(v), acc, gmailID).Scan(&id)
	return id, err
}

func visible(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, id).Scan(&ok)
		return ok, err
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.SchemaRLSCheck(t, d, nil)
	t.Run("google_accounts", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, seedAccount, visible("google_accounts"), dbtest.PrivateOnly())
	})
	t.Run("emails", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, seedEmail, visible("emails"), dbtest.PrivateOnly())
	})
	t.Run("email_attachments", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			email, err := seedEmail(ctx, tx, s, scope.Private)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO email_attachments (owner_id, household_id, visibility, email_id, part_index, mime_type)
				VALUES ($1, $2, $3, $4, 0, 'application/pdf') RETURNING id`, s.UserID, s.HouseholdID, string(v), email).Scan(&id)
			return id, err
		}, visible("email_attachments"), dbtest.PrivateOnly())
	})
	t.Run("email_parts", func(t *testing.T) {
		// Messages inside a mail (§9.85) are as private as the mail.
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			email, err := seedEmail(ctx, tx, s, scope.Private)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO email_parts (owner_id, household_id, visibility, email_id, path, format, subject)
				VALUES ($1, $2, $3, $4, '0', 'eml', 'inner') RETURNING id`, s.UserID, s.HouseholdID, string(v), email).Scan(&id)
			return id, err
		}, visible("email_parts"), dbtest.PrivateOnly())
	})
	t.Run("mail_extractions", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			email, err := seedEmail(ctx, tx, s, scope.Private)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, visibility, email_id, kind)
				VALUES ($1, $2, $3, $4, 'receipt') RETURNING id`, s.UserID, s.HouseholdID, string(v), email).Scan(&id)
			return id, err
		}, visible("mail_extractions"))
	})
}

// TestPrivacy covers §9.11 through the use cases: the spouse sees no mail, cannot make an email
// shared, and sees a shared receipt without its source email.
func TestPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	acc := f.mustLink(t, a, "sub-a", port.CapGmail)
	email := f.ingest(t, a, acc, "d001", rawMail("REWE <ebon@rewe.de>", "Dein eBon", "Summe 54,12"))
	var receipt uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := storeClassification(ctx, tx, email, KindReceipt, ByLLM, nil, "fake", "m"); err != nil {
			return err
		}
		total, cur := "54.12", "EUR"
		var err error
		receipt, _, err = upsertExtraction(ctx, tx, a, email, newExtraction{kind: ExtractReceipt, merchant: "REWE", total: &total, currency: &cur})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The receipt came with a PDF that became a document (shared with the household, so only the
	// email's privacy keeps the link from the spouse).
	var docID uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type, size_bytes, filename, title, source)
			VALUES ($1, $2, 'household', gen_random_uuid(), sha256('x'::bytea), 'application/pdf', 1, 'eBon.pdf', 'eBon', 'gmail') RETURNING id`,
			a.UserID, a.HouseholdID).Scan(&docID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO email_attachments (owner_id, household_id, email_id, part_index, filename, mime_type, document_id)
			VALUES ($1, $2, $3, 1, 'eBon.pdf', 'application/pdf', $4), ($1, $2, $3, 2, 'logo.png', 'image/png', NULL)`,
			a.UserID, a.HouseholdID, email, docID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// The spouse sees no email, in any view.
	for _, v := range []View{ViewTriage, ViewAll} {
		page, err := f.svc.ListEmails(ctx, b, v, "", time.Time{}, 0)
		if err != nil || len(page.Items) != 0 {
			t.Fatalf("spouse %s view: %+v %v", v, page.Items, err)
		}
	}
	if _, err := f.svc.GetEmail(ctx, b, email); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse get: %v", err)
	}
	if _, err := f.svc.SetDone(ctx, b, email, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse done: %v", err)
	}
	if c, err := f.svc.Counts(ctx, b); err != nil || c.Triage != 0 || c.Receipts != 0 {
		t.Fatalf("spouse counts: %+v %v", c, err)
	}
	if refs, err := resolveAs(f, b, EmailResolver{}, email); err != nil || len(refs) != 0 {
		t.Fatalf("spouse resolves the email: %v %v", refs, err)
	}
	if n, err := chunksAs(f, b, email); err != nil || n != 0 {
		t.Fatalf("spouse chunks the email: %d %v", n, err)
	}
	if n, err := chunksAs(f, a, email); err != nil || n != 1 {
		t.Fatalf("owner chunks: %d %v", n, err)
	}

	// Nobody can make an email household-visible: the table refuses it.
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE emails SET visibility = 'household' WHERE id = $1`, email)
		return err
	})
	if err == nil {
		t.Fatal("an email became household-visible")
	}

	// The owner shares the receipt; the spouse sees the facts but not the email.
	if _, err := f.svc.ShareExtraction(ctx, b, receipt, scope.Household); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse shares a private receipt: %v", err)
	}
	shared, err := f.svc.ShareExtraction(ctx, a, receipt, scope.Household)
	if err != nil || shared.Visibility != scope.Household {
		t.Fatalf("share: %+v %v", shared, err)
	}
	seen, err := f.svc.GetExtraction(ctx, b, receipt)
	if err != nil || seen.Merchant != "REWE" || seen.Source != nil || seen.OwnerName != "A" {
		t.Fatalf("spouse view of a shared receipt: %+v %v", seen, err)
	}
	if _, err := f.svc.ShareExtraction(ctx, b, receipt, scope.Private); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse unshares: %v", err)
	}
	list, err := f.svc.ListExtractions(ctx, b, ExtractionFilter{Kind: ExtractReceipt})
	if err != nil || len(list.Items) != 1 || list.Items[0].Source != nil {
		t.Fatalf("spouse list: %+v %v", list.Items, err)
	}
	if refs, err := resolveAs(f, b, ExtractionResolver{}, receipt); err != nil || len(refs) != 1 || refs[0].Title != "REWE · 54.12 EUR" {
		t.Fatalf("spouse resolves the shared receipt: %+v %v", refs, err)
	}
	// The email itself is still invisible to the spouse.
	if _, err := f.svc.GetEmail(ctx, b, email); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sharing the receipt exposed the email: %v", err)
	}
	// The owner's view keeps the source.
	own, err := f.svc.GetExtraction(ctx, a, receipt)
	if err != nil || own.Source == nil || own.Source.Subject != "Dein eBon" {
		t.Fatalf("owner view: %+v %v", own, err)
	}
	// ...with the PDF to open in the viewer; the spouse gets no link to it from the receipt.
	if d := own.Source.Documents; len(d) != 1 || d[0].ID != docID || d[0].Filename != "eBon.pdf" {
		t.Fatalf("owner source documents: %+v", d)
	}
	ownList, err := f.svc.ListExtractions(ctx, a, ExtractionFilter{Kind: ExtractReceipt})
	if err != nil || len(ownList.Items) != 1 || ownList.Items[0].Source == nil || len(ownList.Items[0].Source.Documents) != 1 {
		t.Fatalf("owner list: %+v %v", ownList.Items, err)
	}
	if apiX := extraction(seen, b); apiX.Source != nil {
		t.Fatalf("spouse API view has a source: %+v", apiX.Source)
	}
	if apiX := extraction(own, a); apiX.Source == nil || len(apiX.Source.Documents) != 1 || apiX.Source.Documents[0].Id != docID {
		t.Fatalf("owner API view: %+v", apiX.Source)
	}
	// The agent tool searches the caller's own extractions only.
	out, err := searchForAgent(ctx, f.svc, b, SearchExtractionsInput{Query: "REWE"})
	if err != nil || len(out.Results) != 0 {
		t.Fatalf("spouse agent search: %+v %v", out, err)
	}
	out, err = searchForAgent(ctx, f.svc, a, SearchExtractionsInput{Query: "rew", Kind: "receipt"})
	if err != nil || len(out.Results) != 1 || out.Results[0].Total != "54.12" || out.Results[0].EmailRef != "email:"+email.String() {
		t.Fatalf("owner agent search: %+v %v", out, err)
	}
}

func resolveAs(f *fixture, s scope.Scope, r interface {
	Resolve(context.Context, pgx.Tx, []uuid.UUID) ([]refs.Ref, error)
}, id uuid.UUID) ([]refs.Ref, error) {
	var out []refs.Ref
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		out, err = r.Resolve(context.Background(), tx, []uuid.UUID{id})
		return err
	})
	return out, err
}

func chunksAs(f *fixture, s scope.Scope, id uuid.UUID) (int, error) {
	n := 0
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		cs, err := Chunker{}.Chunks(context.Background(), tx, id)
		n = len(cs)
		return err
	})
	return n, err
}
