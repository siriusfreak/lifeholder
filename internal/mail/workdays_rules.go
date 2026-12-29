package mail

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Workday rules (ARCHITECTURE.md §9.73): a provider-specific reader of workday mails, such as a
// coworking operator's bookings and check-ins or an HR system's time-off notices (the hibob
// plugin's): Deps.WorkdayRules, then the rules plugins contribute (Module.UseWorkdayRules, ADR 0001
// §4). The scan asks the rules in order after the built-in office desk bookings and before travel
// bookings; the first whose Match says yes reads the mail. A rule may answer a revoke
// (port.WorkdayRevoke: a cancelled leave removes an earlier approval of its days). A rule sees
// only the candidate mail (a forward already resolved to the forwarded message) and answers with
// days and a place; the signal is stored like the built-in readers' (kind, days, place, the
// sender's domain), never the mail's text.

// UseWorkdayRules appends rules after Deps.WorkdayRules (the composition root's Bind, before the
// module starts: the contributions of the plugins, in their units' order).
func (m *Module) UseWorkdayRules(rules ...WorkdayRule) {
	m.workdays.rules = append(m.workdays.rules, rules...)
}

// ruleFor is the first rule that claims the candidate, or nil.
func (w *WorkdayScanner) ruleFor(in mailInput) *workdayRule {
	m := WorkdayMail{FromAddr: in.FromAddr, Subject: in.Subject, Body: in.Body, Sent: in.Sent, Forwarded: in.Forwarded}
	for i := range w.rules {
		if r := &w.rules[i]; r.Match != nil && r.Read != nil && r.Match(m) {
			return &workdayRule{rule: r, mail: m}
		}
	}
	return nil
}

// workdayRule is a rule bound to the candidate it claimed.
type workdayRule struct {
	rule *WorkdayRule
	mail WorkdayMail
}

func (r *workdayRule) read() workdayRead {
	got := r.rule.Read(r.mail)
	if got.Kind == "" {
		return workdayRead{}
	}
	if got.To.Before(got.From) {
		got.To = got.From
	}
	return workdayRead{kind: got.Kind, from: got.From, to: got.To, halfDay: got.HalfDay, place: truncateRunes(got.Place, 80)}
}

// signalsFor are the workday signals of the caller's scan: the built-in ones, the rules' in their
// order, then the household's pack's. A signal of another purpose, or one port.CheckSignals refuses
// on its own (logged), is left out.
func (w *WorkdayScanner) signalsFor(ctx context.Context, s scope.Scope) []port.Signal {
	all := slices.Clone(workdaySignals)
	for _, r := range w.rules {
		all = append(all, r.AllSignals()...)
	}
	if w.signals != nil {
		for _, p := range port.WorkdayPurposes {
			all = append(all, w.signals(ctx, s, p)...)
		}
	}
	out := all[:0]
	for _, sig := range all {
		if !sig.Purpose.Workday() {
			continue
		}
		if err := port.CheckSignals([]port.Signal{sig}); err != nil {
			if w.logger != nil {
				w.logger.Warn("mail: workday signal left out", "signal", sig.Key, "err", err)
			}
			continue
		}
		out = append(out, sig)
	}
	return out
}

// travelSenders is the union of the trip signals' sender patterns, matched on a sender's domain
// in Go (nil when there is none). A pattern Go cannot compile (a PostgreSQL-only escape) is left
// out of it; it still preselects in the query.
func travelSenders(sigs []port.Signal) *regexp.Regexp {
	var alts []string
	for _, sig := range sigs {
		if sig.Purpose != port.SignalWorkdayTrip || sig.Sender == "" {
			continue
		}
		if _, err := regexp.Compile(sig.Sender); err != nil {
			continue
		}
		alts = append(alts, "(?:"+sig.Sender+")")
	}
	if len(alts) == 0 {
		return nil
	}
	return regexp.MustCompile(`(?i)` + strings.Join(alts, "|"))
}
