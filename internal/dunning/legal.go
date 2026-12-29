package dunning

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The law that reads and judges the letters is the household's country's (dunninglaw.Law, ADR 0004
// §5; the German law — Verjährung, Verzug, RDG and RVG, the Mahnverfahren — is
// packs/de/regimes/dunning). Without one the register keeps the letters entered by hand, their
// cases, links, payments and statuses, and reminds of a letter's pay-by day; it reads no letter from
// documents or mail and reports no legal finding, no statutory deadline and no reply (neutralLaw).

// Source is a citation the UI links (dunninglaw).
type Source = dunninglaw.Source

// FeeCheck is what a collector may charge for the claim under the law (dunninglaw).
type FeeCheck = dunninglaw.FeeCheck

// law is the dunning law of the caller's household; false: none, the register runs without legal
// checks (neutralLaw).
func (s *Service) law(ctx context.Context, sc scope.Scope) (dunninglaw.Law, bool) {
	if l, ok := regimes.Of(ctx, s.laws, sc); ok {
		return l, true
	}
	return neutralLaw{}, false
}

// rules are the deadline rules of the caller's household (Deps.Regions; nil: the installation
// default).
func (s *Service) rules(ctx context.Context, sc scope.Scope) region.DeadlineRules {
	_, rules := region.Resolve(ctx, s.regions, sc)
	return rules
}

// errNoLaw answers a reply letter without a dunning law.
var errNoLaw = fmt.Errorf("%w: no reply letter without a dunning law for the household's country", ErrInvalid)

// neutralLaw is the register without a dunning law: no text is read as a letter, nothing is
// checked, the deadline is the day the letter names or two weeks after it (the owner's reminder,
// not a statutory term), and there is no reply letter.
type neutralLaw struct{}

var _ dunninglaw.Law = neutralLaw{}

func (neutralLaw) Language() string                            { return "" }
func (neutralLaw) Classify(string, string) (string, int, bool) { return "", 0, false }

func (neutralLaw) Parse(in ReadInput) Facts {
	f := Facts{Stage: StageMahnung, LetterDate: in.Date}
	if f.LetterDate == nil {
		f.LetterDate = in.Received
	}
	return f
}

func (neutralLaw) Evaluate(in dunninglaw.CheckInput) Evaluation {
	l := in.Letter
	if l.PayBy != nil {
		return Evaluation{Deadline: l.PayBy, DeadlineKind: dunninglaw.DeadlinePayBy}
	}
	dl := l.Day.AddDate(0, 0, dunninglaw.ReplyDays)
	return Evaluation{Deadline: &dl, DeadlineKind: dunninglaw.DeadlineReply}
}

func (neutralLaw) Reply(dunninglaw.Letter, Evaluation, *dunninglaw.Payment, ReplyInput, time.Time) (Reply, error) {
	return Reply{}, errNoLaw
}

// Reading a letter is the law's (dunninglaw.Law Classify and Parse; the German wordlists and
// patterns are packs/de/regimes/dunning): the document's transcription or the mail's subject and
// body come in, the facts go into the owner's private row. The stages are the register's stored
// vocabulary.

// Stages of a letter, from the mildest to the court (dunninglaw).
const (
	StageReminder         = dunninglaw.StageReminder
	StageMahnung          = dunninglaw.StageMahnung
	StageInkasso          = dunninglaw.StageInkasso
	StageLawyer           = dunninglaw.StageLawyer
	StageCourtOrder       = dunninglaw.StageCourtOrder
	StageEnforcementOrder = dunninglaw.StageEnforcementOrder
)

// Stages lists the stages in order.
var Stages = dunninglaw.Stages

// The law's types (dunninglaw).
type (
	ReadInput = dunninglaw.ReadInput
	Facts     = dunninglaw.Facts
)

func validStage(s string) bool { return dunninglaw.ValidStage(s) }

// court reports whether the stage is a court's order (a hard deadline).
func court(stage string) bool { return dunninglaw.Court(stage) }

// normRef is a reference as the register stores and compares it.
func normRef(s string) string {
	return strings.ToUpper(strings.Trim(strings.TrimSpace(s), "-/."))
}

// Reply letters are the law's (dunninglaw.Law Reply): texts in its legal language (Reply.Lang; the
// German law writes German, packs/de/regimes/dunning) the owner prints or copies and sends
// themselves — nothing is stored, nothing is sent, nothing leaves the app. The UI around them is in
// the reader's locale.

// The law's types (dunninglaw).
type (
	ReplyInput = dunninglaw.ReplyInput
	Reply      = dunninglaw.Reply
)

// buildReply writes the reply of kind to letter l under law (ev its evaluation, p the payment
// found); without a law there is none.
func buildReply(law dunninglaw.Law, l Letter, ev Evaluation, p *Payment, in ReplyInput, today time.Time) (Reply, error) {
	return lawOr(law).Reply(lawLetter(l), ev, lawPayment(p), in, today)
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
