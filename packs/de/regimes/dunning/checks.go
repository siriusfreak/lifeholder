package dunning

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
)

// The checks of a letter under German law (pure, computed on read): was it paid already, is the
// claim time-barred, are the Inkasso costs, the Mahngebühren and the interest within what the law
// allows, does the letter give what § 13a RDG requires, and which deadline applies. Each finding
// carries a code the UI words in ru/en, its figures, and the sources it relies on. The code moved
// here unchanged from internal/dunning/checks.go (K9b); the register's own rule that a settled
// letter asks nothing of the owner stays in the register.

// The register's values (dunninglaw).
const (
	SevCritical = dunninglaw.SevCritical
	SevWarn     = dunninglaw.SevWarn
	SevInfo     = dunninglaw.SevInfo

	FCourtDeadline     = dunninglaw.FCourtDeadline
	FPaidBefore        = dunninglaw.FPaidBefore
	FPaidAfter         = dunninglaw.FPaidAfter
	FTimeBarred        = dunninglaw.FTimeBarred
	FTimeBarredSoon    = dunninglaw.FTimeBarredSoon
	FClaimDateUnknown  = dunninglaw.FClaimDateUnknown
	FCollectionOverMax = dunninglaw.FCollectionOverMax
	FCollectionHigh    = dunninglaw.FCollectionHigh
	FCollectionSimple  = dunninglaw.FCollectionSimple
	FDoubleCosts       = dunninglaw.FDoubleCosts
	FDunningFeeFirst   = dunninglaw.FDunningFeeFirst
	FDunningFeeHigh    = dunninglaw.FDunningFeeHigh
	FFlatFee40         = dunninglaw.FFlatFee40
	FInterestHigh      = dunninglaw.FInterestHigh
	FRDGMissing        = dunninglaw.FRDGMissing
	FUnknownClaim      = dunninglaw.FUnknownClaim
	FNoDefaultShown    = dunninglaw.FNoDefaultShown
	FPublicLaw         = dunninglaw.FPublicLaw

	ReplyPaid       = dunninglaw.ReplyPaid
	ReplyTimeBarred = dunninglaw.ReplyTimeBarred
	ReplyDisputed   = dunninglaw.ReplyDisputed
	ReplyFees       = dunninglaw.ReplyFees
)

// ReplyKinds lists the reply kinds.
var ReplyKinds = dunninglaw.ReplyKinds

// The law's types (dunninglaw).
type (
	Finding    = dunninglaw.Finding
	Letter     = dunninglaw.Letter
	Payment    = dunninglaw.Payment
	Invoice    = dunninglaw.Invoice
	CheckInput = dunninglaw.CheckInput
	Evaluation = dunninglaw.Evaluation
	FeeCheck   = dunninglaw.FeeCheck
)

func money(d decimal.Decimal) string { return d.StringFixed(2) }
func date(t time.Time) string        { return t.Format(time.DateOnly) }

// replyDays is how long the owner gets to answer a letter that names no day.
const replyDays = dunninglaw.ReplyDays

// Evaluate runs every check.
func Evaluate(in CheckInput) Evaluation {
	l := in.Letter
	var ev Evaluation
	add := func(code, sev string, params map[string]string, src ...Source) {
		ev.Findings = append(ev.Findings, Finding{Code: code, Severity: sev, Params: params, Sources: src})
	}
	day := l.Day

	// Deadline.
	switch {
	case l.Stage == StageCourtOrder:
		dl := courtDeadline(in.DeadlineRules(), servedOn(l))
		ev.Deadline, ev.DeadlineKind = &dl, "widerspruch"
		add(FCourtDeadline, SevCritical, map[string]string{"deadline": date(dl), "kind": "widerspruch"},
			srcZPO692, srcZPO694, srcVzMahn)
	case l.Stage == StageEnforcementOrder:
		dl := courtDeadline(in.DeadlineRules(), servedOn(l))
		ev.Deadline, ev.DeadlineKind = &dl, "einspruch"
		add(FCourtDeadline, SevCritical, map[string]string{"deadline": date(dl), "kind": "einspruch"},
			srcZPO700, srcZPO339, srcVzMahn)
	case l.PayBy != nil:
		ev.Deadline, ev.DeadlineKind = l.PayBy, "pay_by"
	default:
		dl := day.AddDate(0, 0, replyDays)
		ev.Deadline, ev.DeadlineKind = &dl, "reply"
	}

	if l.PublicLaw {
		add(FPublicLaw, SevInfo, nil, srcAO228)
	}

	// Paid already.
	if p := in.Payment; p != nil {
		params := map[string]string{"date": date(p.Date), "amount": money(p.Amount), "name": p.Name, "account": p.Account}
		if paidBefore(l, *p) {
			add(FPaidBefore, SevCritical, params, srcBGB362)
			ev.Replies = append(ev.Replies, ReplyPaid)
		} else {
			add(FPaidAfter, SevInfo, params)
		}
	}

	// Verjährung (private-law claims; a title runs 30 years once the Einspruch period is over). The
	// period starts at the end of the year the claim arose — when the invoice fell due (§ 199 Abs. 1
	// BGB): the later of the invoice's and the due day, on the safe side. The Einrede can be raised
	// today (§ 214 BGB), so the period is judged on today — unless a Mahnbescheid of the case was
	// served before it ended (§ 204 Abs. 1 Nr. 3 BGB suspends it).
	claimDay := l.ClaimDate
	if claimDay == nil && in.Invoice != nil && in.Invoice.Date != nil {
		claimDay = in.Invoice.Date
	}
	if l.DueDate != nil && (claimDay == nil || l.DueDate.After(*claimDay)) {
		claimDay = l.DueDate
	}
	if !l.PublicLaw {
		switch {
		case claimDay != nil:
			end := limitationEnd(*claimDay)
			ev.LimitationEnd = &end
			params := map[string]string{"claim_date": date(*claimDay), "end": date(end)}
			ref := in.Today
			if ref.Before(day) {
				ref = day
			}
			suspended := court(l.Stage) && !day.After(end)
			for _, e := range in.Earlier {
				suspended = suspended || (court(e.Stage) && !e.Day.After(end))
			}
			switch {
			case suspended:
			case ref.After(end):
				add(FTimeBarred, SevCritical, params, srcBGB195, srcBGB199, srcBGB214, srcBGB212, srcBGB204)
				ev.Replies = append(ev.Replies, ReplyTimeBarred)
			case !end.After(in.Today.AddDate(0, 6, 0)):
				add(FTimeBarredSoon, SevInfo, params, srcBGB195, srcBGB199, srcBGB212, srcBGB204)
			}
		case in.Payment == nil:
			add(FClaimDateUnknown, SevInfo, nil, srcBGB195, srcBGB199)
		}
	}

	// Costs.
	if !l.PublicLaw {
		evalCosts(in, &ev, add)
	}

	// Is the claim known at all?
	if in.Invoice == nil && !in.HasContract && in.Payment == nil && !l.PublicLaw {
		add(FUnknownClaim, SevWarn, nil, srcVzbv, srcVzCheck, srcRDG13a)
	}
	if collecting(l.Stage) && !l.PublicLaw && (l.Creditor == "" || (len(l.InvoiceRefs) == 0 && l.ClaimDate == nil)) {
		params := map[string]string{}
		if l.Creditor == "" {
			params["creditor"] = "missing"
		}
		if len(l.InvoiceRefs) == 0 && l.ClaimDate == nil {
			params["ground"] = "missing"
		}
		add(FRDGMissing, SevWarn, params, srcRDG13a)
	}

	// Replies: disputing always fits an open claim; fees when the costs are the problem.
	for _, f := range ev.Findings {
		switch f.Code {
		case FCollectionOverMax, FCollectionHigh, FDunningFeeFirst, FDunningFeeHigh, FFlatFee40, FInterestHigh, FDoubleCosts:
			if !containsStr(ev.Replies, ReplyFees) {
				ev.Replies = append(ev.Replies, ReplyFees)
			}
		}
	}
	ev.Replies = append(ev.Replies, ReplyDisputed)
	if !containsStr(ev.Replies, ReplyPaid) {
		ev.Replies = append(ev.Replies, ReplyPaid)
	}
	if !containsStr(ev.Replies, ReplyTimeBarred) {
		ev.Replies = append(ev.Replies, ReplyTimeBarred)
	}
	return ev
}

// servedOn is the day a court order counts as served: the day the owner typed (the date on the
// yellow envelope), else — to be safe — the order's own date, which is never after the service; the
// day a scan was filed (or a letter entered) may be days later and would push the Notfrist too far
// out. Correcting other facts keeps the filing day unconfirmed (ReceivedManual stays false).
func servedOn(l Letter) time.Time {
	if l.ReceivedManual && l.ReceivedOn != nil {
		return *l.ReceivedOn
	}
	if l.LetterDate != nil {
		return *l.LetterDate
	}
	return l.Day
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func evalCosts(in CheckInput, ev *Evaluation, add func(string, string, map[string]string, ...Source)) {
	l := in.Letter
	day := l.Day
	first := len(in.Earlier) == 0

	// Inkasso / lawyer fees against the RVG.
	if l.CollectionFees != nil && l.CollectionFees.IsPositive() && l.Principal != nil {
		if caps, ok := collectionCaps(*l.Principal, day); ok {
			ev.Fees = &caps
			params := map[string]string{"charged": money(*l.CollectionFees), "usual": money(caps.UsualGross),
				"max": money(caps.MaxGross), "simple": money(caps.SimpleGross), "value": money(caps.Value), "table": caps.Table}
			src := []Source{srcRDG13e, srcRVG13, srcRVGVV}
			switch {
			case l.CollectionFees.GreaterThan(caps.MaxGross.Add(decimal.RequireFromString("0.01"))):
				add(FCollectionOverMax, SevWarn, params, src...)
			case l.CollectionFees.GreaterThan(caps.UsualGross.Add(decimal.RequireFromString("0.01"))):
				add(FCollectionHigh, SevWarn, params, src...)
			}
			if first || !collectingBefore(in.Earlier) {
				add(FCollectionSimple, SevInfo, params, src...)
			}
		}
		if collecting(l.Stage) && !anyDefault(in.Earlier) && l.DueDate == nil {
			add(FNoDefaultShown, SevInfo, nil, srcBGB286, srcRDG13e)
		}
		if l.Stage == StageLawyer && collectingStage(in.Earlier, StageInkasso) {
			add(FDoubleCosts, SevWarn, nil, srcRDG13f)
		}
	}

	// Mahngebühren.
	if l.DunningFees != nil && l.DunningFees.IsPositive() {
		params := map[string]string{"charged": money(*l.DunningFees), "usual": money(maxDunningFee)}
		letters := 1
		if collecting(l.Stage) || court(l.Stage) {
			letters = max(countReminders(in.Earlier), 2) // an Inkasso adds the creditor's reminders up
		}
		limit := maxDunningFee.Mul(decimal.NewFromInt(int64(letters)))
		params["letters"] = decimal.NewFromInt(int64(letters)).String()
		params["limit"] = money(limit)
		if (l.Stage == StageReminder || (l.Stage == StageMahnung && l.Level <= 1)) && first && l.DueDate == nil {
			add(FDunningFeeFirst, SevWarn, params, srcBGB286, srcErfurt)
		} else if l.DunningFees.GreaterThan(limit) {
			add(FDunningFeeHigh, SevWarn, params, srcErfurt, srcBGB286)
		}
	}

	if l.FlatFee40 {
		add(FFlatFee40, SevWarn, nil, srcBGB288)
	}

	// Interest.
	if maxRate, ok := maxConsumerRate(day); ok {
		params := map[string]string{"max": maxRate.StringFixed(2)}
		switch {
		case l.InterestRate != nil && l.InterestRate.GreaterThan(maxRate.Add(decimal.RequireFromString("0.005"))):
			params["rate"] = l.InterestRate.StringFixed(2)
			add(FInterestHigh, SevWarn, params, srcBGB288, srcBasis)
		case l.InterestRate == nil && l.Interest != nil && l.Interest.IsPositive() && l.Principal != nil:
			since := l.DueDate
			if since == nil && l.ClaimDate != nil {
				d := l.ClaimDate.AddDate(0, 0, 30)
				since = &d
			}
			if since != nil && since.Before(day) {
				days := decimal.NewFromInt(int64(day.Sub(*since).Hours() / 24))
				allowed := l.Principal.Mul(maxRate).Div(decimal.NewFromInt(100)).Mul(days).Div(decimal.NewFromInt(365)).Round(2)
				if l.Interest.GreaterThan(allowed.Mul(decimal.RequireFromString("1.1")).Add(decimal.NewFromInt(1))) {
					params["charged"], params["allowed"], params["since"] = money(*l.Interest), money(allowed), date(*since)
					add(FInterestHigh, SevWarn, params, srcBGB288, srcBasis)
				}
			}
		}
	}
}

// anyDefault reports whether an earlier letter put the debtor in default (a Mahnung or more).
func anyDefault(earlier []Letter) bool {
	for _, e := range earlier {
		if e.Stage != StageReminder || e.Level > 0 {
			return true
		}
	}
	return len(earlier) > 0
}

func collectingBefore(earlier []Letter) bool {
	for _, e := range earlier {
		if collecting(e.Stage) {
			return true
		}
	}
	return false
}

func collectingStage(earlier []Letter, stage string) bool {
	for _, e := range earlier {
		if e.Stage == stage {
			return true
		}
	}
	return false
}

func countReminders(earlier []Letter) int {
	n := 0
	for _, e := range earlier {
		if e.Stage == StageReminder || e.Stage == StageMahnung {
			n++
		}
	}
	return n
}
