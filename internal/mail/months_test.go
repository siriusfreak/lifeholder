package mail

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// seedMail inserts one of s's emails that came at at, classified as kind.
func seedMail(ctx context.Context, tx pgx.Tx, s scope.Scope, at string, kind Kind) (uuid.UUID, error) {
	id, err := seedEmail(ctx, tx, s, scope.Private)
	if err != nil {
		return uuid.Nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE emails SET internal_at = $2::timestamptz, kind = $3, subject = 'mail ' || $2::text WHERE id = $1`, id, at, string(kind))
	return id, err
}

func monthsString(ms []MonthCount) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = fmt.Sprintf("%s:%d", m.Month, m.Count)
	}
	return strings.Join(parts, " ")
}

// The month jumper of the mail lists: months with counts and a list that starts at the end of a
// month, in the household's zone, and never anything of the spouse's mail (§9.11).
func TestEmailMonthsAndBefore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		for _, m := range []struct {
			at   string
			kind Kind
		}{
			{"2026-11-20T09:00:00Z", KindReceipt},
			// 00:30 on 1 November in Berlin: November's, not October's.
			{"2026-10-31T23:30:00Z", KindInvoice},
			{"2026-10-15T09:00:00Z", KindOrder},
			{"2026-10-02T09:00:00Z", KindPersonal},
			{"2025-03-01T09:00:00Z", KindReceipt},
		} {
			if _, err := seedMail(ctx, tx, a, m.at, m.kind); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		for _, at := range []string{"2026-09-10T09:00:00Z", "2026-11-02T09:00:00Z"} {
			if _, err := seedMail(ctx, tx, b, at, KindReceipt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		who  scope.Scope
		view View
		want string
	}{
		{a, ViewAll, "2026-11:2 2026-10:2 2025-03:1"},
		// Personal mail is not triage's business.
		{a, ViewTriage, "2026-11:2 2026-10:1 2025-03:1"},
		// The spouse counts only their own mail: none of A's months show up.
		{b, ViewAll, "2026-11:1 2026-09:1"},
	} {
		ms, err := f.svc.EmailMonths(ctx, tc.who, tc.view)
		if err != nil || monthsString(ms) != tc.want {
			t.Errorf("%s months as %v: %q %v, want %q", tc.view, tc.who.UserID == a.UserID, monthsString(ms), err, tc.want)
		}
	}
	if _, err := f.svc.EmailMonths(ctx, a, "spam"); err == nil {
		t.Error("bad view accepted")
	}

	// Jump to October: the list starts at its end and pages on into older months.
	before := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var got []string
	cursor := ""
	for range 5 {
		page, err := f.svc.ListEmails(ctx, a, ViewAll, cursor, before, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Items {
			got = append(got, e.InternalAt.UTC().Format(time.DateOnly))
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	if want := "2026-10-15 2026-10-02 2025-03-01"; strings.Join(got, " ") != want {
		t.Fatalf("before November: %v, want %s", got, want)
	}
	// The spouse jumping to the same month sees only their own September mail.
	page, err := f.svc.ListEmails(ctx, b, ViewAll, "", before, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].OwnerID != b.UserID {
		t.Fatalf("spouse before November: %+v %v", page.Items, err)
	}
}

// Extraction months follow the list's visibility and scope: the spouse counts only their own and
// what was shared with them, never a private receipt of the other's mail.
func TestExtractionMonthsAndBefore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	day := func(s string) *time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return &d
	}
	seed := func(s scope.Scope, merchant string, on *time.Time, mailAt string, v scope.Visibility) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			email, err := seedMail(ctx, tx, s, mailAt, KindInvoice)
			if err != nil {
				return err
			}
			id, _, err := upsertExtraction(ctx, tx, s, email, newExtraction{kind: ExtractInvoice, merchant: merchant, occurredOn: on})
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE mail_extractions SET visibility = $2 WHERE id = $1`, id, string(v))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed(a, "a-private-oct", day("2026-10-20"), "2026-11-03T09:00:00Z", scope.Private)
	seed(a, "a-shared-sep", day("2026-09-05"), "2026-09-06T09:00:00Z", scope.Household)
	// Undated: listed when its mail came, 00:30 on 1 August in Berlin.
	seed(a, "a-undated", nil, "2026-07-31T22:30:00Z", scope.Private)
	seed(b, "b-private-oct", day("2026-10-01"), "2026-10-01T09:00:00Z", scope.Private)

	for _, tc := range []struct {
		name string
		who  scope.Scope
		sc   ListScope
		want string
	}{
		{"owner all", a, ListAll, "2026-10:1 2026-09:1 2026-08:1"},
		{"owner household", a, ListHousehold, "2026-09:1"},
		{"spouse all", b, ListAll, "2026-10:1 2026-09:1"},
		{"spouse mine", b, ListMine, "2026-10:1"},
	} {
		ms, err := f.svc.ExtractionMonths(ctx, tc.who, ExtractionFilter{Kind: ExtractInvoice, Scope: tc.sc})
		if err != nil || monthsString(ms) != tc.want {
			t.Errorf("%s: %q %v, want %q", tc.name, monthsString(ms), err, tc.want)
		}
	}
	if ms, err := f.svc.ExtractionMonths(ctx, a, ExtractionFilter{Kind: ExtractReceipt}); err != nil || len(ms) != 0 {
		t.Errorf("receipts: %v %v", ms, err)
	}

	list := func(s scope.Scope, before string) string {
		t.Helper()
		var names []string
		cursor := ""
		for range 5 {
			page, err := f.svc.ListExtractions(ctx, s, ExtractionFilter{Kind: ExtractInvoice, Before: *day(before), Cursor: cursor, Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range page.Items {
				names = append(names, x.Merchant)
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		return strings.Join(names, " ")
	}
	if got, want := list(a, "2026-10-01"), "a-shared-sep a-undated"; got != want {
		t.Errorf("owner before October: %q, want %q", got, want)
	}
	if got, want := list(a, "2026-08-01"), ""; got != want {
		t.Errorf("owner before August: %q, want %q", got, want)
	}
	if got, want := list(b, "2026-11-01"), "b-private-oct a-shared-sep"; got != want {
		t.Errorf("spouse before November: %q, want %q", got, want)
	}
}
