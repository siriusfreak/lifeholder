package dunning

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
)

// TestWithoutDunningLaw: a household whose country has no dunning law keeps the letters entered by
// hand, their payments and statuses, and is reminded of the pay-by day; no document or mail is read
// as a letter, and there is no legal finding, no court deadline and no reply letter (ADR 0004 §5).
func TestWithoutDunningLaw(t *testing.T) {
	for name, law := range map[string]regimes.Resolver[dunninglaw.Law]{"nil": nil, "none": regimes.None[dunninglaw.Law]()} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t, at("2026-11-21"))
			f.svc.laws = law
			a := f.hh.A
			// The Inkasso letter the German law reads, finds paid before and over the fee caps.
			f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "Zahlungsaufforderung", Text: inkassoText,
				Issuer: "Musterinkasso GmbH", Received: dp("2026-11-05")}}
			if res := f.check(t, a); res.Found != 0 {
				t.Fatalf("a letter read without a law: %+v", res)
			}

			// A court order entered by hand: kept, with the owner's pay-by day, nothing judged.
			v, err := f.svc.Create(ctx, a, Input{Stage: StageCourtOrder, Creditor: "Shop Beispiel", LetterDate: dp("2026-11-18"),
				ReceivedOn: dp("2026-11-20"), ClaimDate: dp("2022-06-01"), PayBy: dp("2026-12-01"), Principal: decp("300"),
				CollectionFees: decp("200"), Total: decp("500")})
			if err != nil {
				t.Fatal(err)
			}
			if len(v.Eval.Findings) != 0 || len(v.Eval.Replies) != 0 || v.Eval.LimitationEnd != nil || v.Eval.Fees != nil ||
				v.Eval.DeadlineKind != dunninglaw.DeadlinePayBy || date(*v.Eval.Deadline) != "2026-12-01" {
				t.Fatalf("evaluation without a law %+v", v.Eval)
			}
			if _, err := f.svc.Reply(ctx, a, v.ID, ReplyInput{Kind: ReplyDisputed}); !errors.Is(err, ErrInvalid) {
				t.Errorf("reply without a law: %v", err)
			}
			f.check(t, a)
			task, ok := taskFor(f.tasks.open(a), v.ID)
			if !ok || task.Due == nil || date(*task.Due) != "2026-12-01" || strings.Contains(task.Notes, "•") {
				t.Errorf("to-do without a law %+v", task)
			}
			// Without a pay-by day it is two weeks after the letter.
			m, err := f.svc.Create(ctx, a, Input{Stage: StageMahnung, Creditor: "Laden", LetterDate: dp("2026-11-10"),
				Principal: decp("20")})
			if err != nil || m.Eval.DeadlineKind != dunninglaw.DeadlineReply || date(*m.Eval.Deadline) != "2026-11-24" {
				t.Fatalf("mahnung %+v %v", m.Eval, err)
			}

			// The payment the owner picks settles the letter as before.
			pay := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2026-11-15"), Amount: decimal.NewFromInt(-20),
				Name: "Laden", Currency: "EUR"}
			f.src.bookings[a.UserID] = []finport.Booking{pay}
			got, err := f.svc.SetPayment(ctx, a, m.ID, &pay.ID)
			if err != nil || got.Payment == nil || got.Payment.TxID != pay.ID || len(got.Eval.Findings) != 0 {
				t.Fatalf("set payment %+v %v", got.Payment, err)
			}
			if l := f.list(t, a, GroupAll); len(l.Items) != 2 || l.Summary.PaidBefore != 0 || l.Summary.TimeBarred != 0 {
				t.Errorf("list without a law %+v", l.Summary)
			}
		})
	}
}

// TestLetterStaysWhenTheLawGoes: letters read under a law are not taken for gone documents when the
// household's law is no longer there (its pack disabled): nothing was read, so nothing is removed.
func TestLetterStaysWhenTheLawGoes(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a := f.hh.A
	f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "Zahlungsaufforderung", Text: inkassoText,
		Issuer: "Musterinkasso GmbH", Received: dp("2026-11-05")}}
	if res := f.check(t, a); res.Found != 1 {
		t.Fatalf("run with the German law %+v", res)
	}
	f.svc.laws = regimes.None[dunninglaw.Law]()
	if res := f.check(t, a); res.Removed != 0 || res.Found != 0 {
		t.Fatalf("run without a law %+v", res)
	}
	l := f.list(t, a, GroupActive)
	if len(l.Items) != 1 || len(l.Items[0].Eval.Findings) != 0 || l.Items[0].Creditor != "Fernsprech Nordwest GmbH" {
		t.Errorf("letter without a law %+v", l.Items)
	}
}

// TestReplyLanguage: the reply is in the law's legal language, not a literal "German".
func TestReplyLanguage(t *testing.T) {
	l := Letter{ID: uuid.New(), Stage: StageMahnung, Creditor: "Laden", LetterDate: dp("2026-11-02"), Status: StatusOpen}
	r, err := buildReply(deLaw, l, Evaluate(CheckInput{Law: deLaw, Letter: l, Today: day("2026-11-21")}), nil,
		ReplyInput{Kind: ReplyDisputed}, day("2026-11-21"))
	if err != nil || r.Lang != deLaw.Language() || r.Lang != "de" {
		t.Errorf("reply %+v %v", r, err)
	}
}
