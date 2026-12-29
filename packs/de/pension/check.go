package pension

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Info statuses.
const (
	InfoNotYet  = "not_yet" // younger than 27
	InfoOK      = "ok"
	InfoDue     = "due" // the next statement is overdue (or none is known)
	InfoUnknown = "unknown"
	InfoEnded   = "ended" // the Regelaltersgrenze is reached / the pension starts: no more letters
)

// infoGrace is how long after the expected day a missing statement becomes a to-do (post, the DRV's
// yearly mailing runs over several months).
const infoGrace = 45

// InfoState is when the next Renteninformation / Rentenauskunft is expected. §109 Abs. 1 SGB VI:
// yearly from the completed 27th year; from 55 every third one is a Rentenauskunft instead (the
// letter still comes every year); it stops once a pension of one's own is paid, at the latest at the
// Regelaltersgrenze.
type InfoState struct {
	Status         string
	Kind           string
	LatestOn       *time.Time
	NextDue        *time.Time
	EligibleOn     *time.Time
	Age            *int
	IntervalMonths int
}

// infoState: retirement is the person's planned pension start (nil: the Regelaltersrente start from
// the birth date).
func infoState(today time.Time, birth, retirement *time.Time, sts []Statement, hasContrib bool) InfoState {
	st := InfoState{Status: InfoUnknown, Kind: KindInfo, IntervalMonths: 12}
	if retirement == nil && birth != nil {
		r := regularStart(*birth)
		retirement = &r
	}
	if retirement != nil && !today.Before(*retirement) {
		st.Status = InfoEnded
		return st
	}
	var latest *Statement
	for i := range sts {
		if sts[i].counts() && sts[i].Kind != KindVerlauf && (latest == nil || sts[i].IssuedOn.After(latest.IssuedOn)) {
			latest = &sts[i]
		}
	}
	if birth != nil {
		a := ageOn(*birth, today)
		st.Age = &a
		if a < 27 {
			e := birth.AddDate(27, 0, -1)
			st.Status, st.EligibleOn = InfoNotYet, &e
			return st
		}
		if a >= 55 {
			// Every third letter from 55 is a Rentenauskunft: expect one when none came in the last
			// three years after turning 55.
			at55 := birth.AddDate(55, 0, -1)
			since := today.AddDate(-3, 0, 0)
			if since.Before(at55) {
				since = at55
			}
			if !slices.ContainsFunc(sts, func(x Statement) bool {
				return x.counts() && x.Kind == KindAuskunft && !x.IssuedOn.Before(since)
			}) {
				st.Kind = KindAuskunft
			}
		}
	}
	if latest == nil {
		if hasContrib {
			st.Status = InfoDue
		}
		return st
	}
	l := latest.IssuedOn
	due := l.AddDate(0, st.IntervalMonths, 0)
	st.LatestOn, st.NextDue, st.Status = &l, &due, InfoOK
	if today.After(due.AddDate(0, 0, infoGrace)) {
		st.Status = InfoDue
	}
	return st
}

func infoKey(due *time.Time) string {
	if due == nil {
		return "pension.info:first"
	}
	return "pension.info:" + due.Format("2006-01")
}

// Overview is everything the page shows.
type Overview struct {
	Profile    Profile
	Statements []Statement
	Periods    []Period
	Gaps       GapResult
	Cutoff     *time.Time
	Info       InfoState
	Projection Projection
	Products   []Product
	EPDelta    map[uuid.UUID]decimal.Decimal
	Today      time.Time
}

// facts are the reads both the page and the run need.
type facts struct {
	profile    Profile
	statements []Statement
	products   []Product
	gapIn      GapInput
	cutoff     *time.Time
	birth      *time.Time
	payrollRV  []decimal.Decimal
	netPay     []decimal.Decimal
}

func (s *Service) loadFacts(ctx context.Context, sc scope.Scope) (facts, error) {
	var f facts
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if f.profile, err = getProfile(ctx, tx); err != nil {
			return err
		}
		if f.statements, err = listStatements(ctx, tx); err != nil {
			return err
		}
		f.products, err = listProducts(ctx, tx)
		return err
	})
	if err != nil {
		return facts{}, err
	}
	markOtherPerson(f.profile.BirthDate, f.statements)
	return f, s.fillPayroll(ctx, sc, &f)
}

// newest returns the newest counting statement matching ok.
func newest(sts []Statement, ok func(Statement) bool) *Statement {
	var out *Statement
	for i := range sts {
		if sts[i].counts() && ok(sts[i]) && (out == nil || !sts[i].IssuedOn.Before(out.IssuedOn)) {
			out = &sts[i]
		}
	}
	return out
}

func (s *Service) fillPayroll(ctx context.Context, sc scope.Scope, f *facts) error {
	today := s.today()
	f.birth = f.profile.BirthDate
	if f.birth == nil {
		if h := newest(f.statements, func(x Statement) bool { return x.BirthHint != nil }); h != nil {
			f.birth = h.BirthHint
		}
	}
	verlauf := newest(f.statements, func(x Statement) bool { return len(x.Periods) > 0 })
	in := GapInput{PayrollMonths: map[time.Time]decimal.Decimal{}, CertificateRV: map[int]decimal.Decimal{},
		Countries: f.profile.ForeignCountries, Reported: f.profile.ForeignReported, Cutoff: monthOf(today).AddDate(0, -1, 0)}
	if verlauf != nil {
		in.Verlauf = verlauf.Periods
		c := reportedUntil(verlauf.IssuedOn)
		in.Cutoff, f.cutoff = c, &c
	}
	if c := newest(f.statements, func(x Statement) bool { return len(x.Contributions) > 0 }); c != nil {
		in.Contributions = c.Contributions
	}
	// Payslip RV months: ten years back at most (payroll only holds what lifeholder imported).
	from := today.Year() - 10
	if s.kv != nil {
		for y := from; y <= today.Year(); y++ {
			cs, err := s.kv.KVContributions(ctx, sc, y)
			if err != nil {
				return err
			}
			for _, c := range cs {
				rv := payde.RV(c)
				if !rv.IsPositive() {
					continue
				}
				m := monthOf(c.Period)
				in.PayrollMonths[m] = in.PayrollMonths[m].Add(rv)
			}
		}
		for m := monthOf(today).AddDate(0, -11, 0); !m.After(monthOf(today)); m = m.AddDate(0, 1, 0) {
			if v, ok := in.PayrollMonths[m]; ok {
				f.payrollRV = append(f.payrollRV, v)
			}
		}
	}
	if s.wages != nil {
		for _, c := range in.Contributions {
			ws, err := s.wages.AnnualWageSummary(ctx, sc, c.Year)
			if err != nil {
				return err
			}
			// Compare only a fully certified year: an employer with payslip months only (certificate
			// not yet in), uncovered months or certificates set aside for review would understate line
			// 23a and raise a false Kontenklärung.
			sum, complete := decimal.Zero, false
			for _, w := range ws {
				if w.PersonID != sc.UserID {
					continue
				}
				if !w.Certificate || w.PayslipMonths > 0 || w.NeedsReview > 0 {
					complete = false
					break
				}
				sum, complete = sum.Add(payde.RV(w)), true
			}
			if complete {
				in.CertificateRV[c.Year] = sum
			}
		}
	}
	if s.salary != nil {
		since := monthOf(today).AddDate(-1, 0, 0)
		for _, y := range []int{today.Year() - 1, today.Year()} {
			ms, err := s.salary.SalaryMatches(ctx, sc, y)
			if err != nil {
				return err
			}
			for _, m := range ms {
				if m.PersonID == sc.UserID && m.PayslipID != uuid.Nil && m.Expected != nil && !m.Period.Before(since) &&
					m.Status != payport.SalarySuperseded && !m.Bonus {
					f.netPay = append(f.netPay, *m.Expected)
				}
			}
		}
	}
	f.gapIn = in
	return nil
}

// Overview reads the caller's pension state.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	f, err := s.loadFacts(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	return s.overviewOf(f), nil
}

func (s *Service) overviewOf(f facts) Overview {
	today := s.today()
	out := Overview{Today: today, Profile: f.profile, Statements: f.statements, Products: f.products, Cutoff: f.cutoff,
		EPDelta: map[uuid.UUID]decimal.Decimal{}}
	out.Gaps = CheckGaps(f.gapIn)
	out.Periods = f.gapIn.Verlauf
	out.Info = infoState(today, f.birth, f.profile.RetirementOn, f.statements, len(f.gapIn.PayrollMonths) > 0 || len(f.statements) > 0)
	latest := newest(f.statements, func(x Statement) bool {
		return x.Kind != KindVerlauf && (x.Entitlement != nil || x.Entgeltpunkte != nil)
	})
	out.Projection = Project(ProjectionInput{Today: today, Profile: f.profile, Latest: latest, BirthHint: f.birth,
		PayrollRV: f.payrollRV, NetPay: f.netPay, Products: f.products})
	// Yearly track: Entgeltpunkte gained since the previous counting statement.
	var prev *decimal.Decimal
	for _, st := range f.statements {
		if !st.counts() || st.Kind == KindVerlauf {
			continue
		}
		ep := statementEPNow(st)
		if ep == nil {
			continue
		}
		if prev != nil {
			out.EPDelta[st.ID] = ep.Sub(*prev).Round(4)
		}
		prev = ep
	}
	return out
}

func statementEPNow(st Statement) *decimal.Decimal {
	if st.Entgeltpunkte != nil && st.Entgeltpunkte.IsPositive() {
		return st.Entgeltpunkte
	}
	if st.Entitlement != nil {
		v := st.Entitlement.Div(rentenwertOn(st.IssuedOn).Value).Round(4)
		return &v
	}
	return nil
}

// CheckResult reports what a run did.
type CheckResult struct {
	Added, Updated, Removed int
	Products                int
	InfoTask, KontenTask    bool
	Findings                int
}

// Check is the person's run: read statements from their documents, sync products, run the gap
// check and keep the to-dos current. Everything happens in the person's own scope.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	changed := false
	if s.docs != nil {
		docs, err := s.docs.PensionDocuments(ctx, sc)
		if err != nil {
			return res, err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			res.Added, res.Updated, res.Removed, err = syncStatements(ctx, tx, sc, docs)
			return err
		}); err != nil {
			return res, err
		}
		changed = res.Added+res.Updated+res.Removed > 0
	}
	if n, err := s.syncProducts(ctx, sc); err != nil {
		return res, err
	} else if n > 0 {
		res.Products, changed = n, true
	}
	f, err := s.loadFacts(ctx, sc)
	if err != nil {
		return res, err
	}
	ov := s.overviewOf(f)
	res.Findings = len(ov.Gaps.Findings)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if changed {
			if err := s.publish(ctx, tx, sc, "ingest"); err != nil {
				return err
			}
		}
		if s.tasks == nil {
			return nil
		}
		loc, err := userLocale(ctx, tx)
		if err != nil {
			return err
		}
		if res.InfoTask, err = s.infoTasks(ctx, sc, loc, f, ov.Info, ov.Gaps.WaitingMonths); err != nil {
			return err
		}
		res.KontenTask, err = s.kontenTask(ctx, tx, sc, loc, f.profile, ov.Gaps)
		return err
	})
	return res, err
}

// syncStatements reads new documents, re-reads older parses and drops statements whose document is
// gone (deleted, or no longer the caller's).
func syncStatements(ctx context.Context, tx pgx.Tx, sc scope.Scope, docs []Document) (added, updated, removed int, err error) {
	existing, err := listStatements(ctx, tx)
	if err != nil {
		return 0, 0, 0, err
	}
	byDoc := map[uuid.UUID]Statement{}
	for _, st := range existing {
		if st.DocumentID != nil {
			byDoc[*st.DocumentID] = st
		}
	}
	seen := map[uuid.UUID]bool{}
	for _, doc := range docs {
		seen[doc.ID] = true
		old, ok := byDoc[doc.ID]
		if ok && (old.Edited || old.ParserVersion >= parserVersion) {
			continue
		}
		p := Parse(doc.Title, doc.Text)
		st := statementFrom(doc, p)
		if ok {
			st.ID = old.ID
			if old.Status == StatusDismissed {
				st.Status = StatusDismissed
			}
			if err := updateStatement(ctx, tx, st); err != nil {
				return 0, 0, 0, err
			}
			if err := replacePeriods(ctx, tx, sc, st.ID, st.Periods); err != nil {
				return 0, 0, 0, err
			}
			updated++
			continue
		}
		if _, err := insertStatement(ctx, tx, sc, st); err != nil {
			return 0, 0, 0, err
		}
		added++
	}
	for id, st := range byDoc {
		if !seen[id] {
			if err := deleteStatement(ctx, tx, st.ID); err != nil {
				return 0, 0, 0, err
			}
			removed++
		}
	}
	return added, updated, removed, nil
}

func statementFrom(doc Document, p Parsed) Statement {
	id := doc.ID
	issued := civil(doc.CreatedAt)
	switch {
	case doc.Date != nil && doc.Date.Year() >= 1990:
		issued = civil(*doc.Date)
	case p.IssuedOn != nil:
		issued = *p.IssuedOn
	}
	st := Statement{DocumentID: &id, Kind: p.Kind, IssuedOn: issued, Entitlement: p.Entitlement, Projected: p.Projected,
		Disability: p.Disability, Entgeltpunkte: p.Entgeltpunkte, RetirementOn: p.RetirementOn, BirthHint: p.BirthHint,
		Contributions: p.Contributions, Periods: p.Periods, Status: StatusParsed, ParserVersion: parserVersion}
	if !p.Plausible() {
		st.Status = StatusReview
	}
	return st
}

// syncProducts upserts the register's policies and payroll's Entgeltumwandlung; the person's values
// (Standmitteilung, status) stay. Returns the number of rows added, changed or removed.
func (s *Service) syncProducts(ctx context.Context, sc scope.Scope) (int, error) {
	var want []Product
	if s.register != nil {
		rs, err := s.register.PensionPolicies(ctx, sc)
		if err != nil {
			return 0, err
		}
		for _, r := range rs {
			p := Product{Kind: r.Kind, Name: firstN(r.Name, 120), Provider: firstN(r.Provider, 120), Source: SourceRegister,
				SourceRef: r.Ref, Status: "active"}
			if p.Name == "" {
				p.Name = firstN(r.Provider, 120)
			}
			if r.Yearly != nil && r.Yearly.IsPositive() {
				m := r.Yearly.Div(d("12")).Round(2)
				p.MonthlyContribution = &m
			}
			want = append(want, p)
		}
	}
	if s.kv != nil {
		today := s.today()
		since := monthOf(today).AddDate(-1, 0, 0)
		sums := map[string]decimal.Decimal{}
		counts := map[string]int{}
		names := map[string]string{}
		for _, y := range []int{today.Year() - 1, today.Year()} {
			cs, err := s.kv.KVContributions(ctx, sc, y)
			if err != nil {
				return 0, err
			}
			for _, c := range cs {
				bav := payde.BAV(c)
				if c.Period.Before(since) || !bav.IsPositive() {
					continue
				}
				k := strings.ToLower(strings.TrimSpace(c.Employer))
				sums[k], counts[k], names[k] = sums[k].Add(bav), counts[k]+1, c.Employer
			}
		}
		for k, sum := range sums {
			m := sum.Div(decimal.NewFromInt(int64(counts[k]))).Round(2)
			want = append(want, Product{Kind: ProductBAV, Name: "Entgeltumwandlung", Provider: firstN(names[k], 120),
				Source: SourcePayroll, SourceRef: firstN("employer:"+k, 200), MonthlyContribution: &m, Status: "active"})
		}
	}
	n := 0
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		have, err := listProducts(ctx, tx)
		if err != nil {
			return err
		}
		byRef := map[string]Product{}
		for _, p := range have {
			if p.Source != SourceManual {
				byRef[p.Source+"|"+p.SourceRef] = p
			}
		}
		// A Direktversicherung / Pensionskasse in the register and the Entgeltumwandlung on payslips
		// are as a rule the same contract: while the register holds a bAV the person has not
		// dismissed, the payslips' conversion is not a product of its own (it would count twice in
		// the Rentenlücke). Dismissing the register row lets the payroll row through.
		registerBAV := slices.ContainsFunc(want, func(w Product) bool {
			if w.Source != SourceRegister || w.Kind != ProductBAV {
				return false
			}
			old, ok := byRef[w.Source+"|"+w.SourceRef]
			return !ok || old.Status != StatusDismissed
		})
		keep := map[string]bool{}
		for _, w := range want {
			k := w.Source + "|" + w.SourceRef
			if keep[k] || (registerBAV && w.Source == SourcePayroll && w.Kind == ProductBAV) {
				continue
			}
			keep[k] = true
			old, ok := byRef[k]
			if !ok {
				if _, err := insertProduct(ctx, tx, sc, w); err != nil {
					return err
				}
				n++
				continue
			}
			if old.Name == w.Name && old.Provider == w.Provider && decEq(old.MonthlyContribution, w.MonthlyContribution) {
				continue
			}
			old.Name, old.Provider, old.MonthlyContribution = w.Name, w.Provider, w.MonthlyContribution
			if err := updateProduct(ctx, tx, old); err != nil {
				return err
			}
			n++
		}
		for k, p := range byRef {
			// Gone from its source (only when that source is wired): the register dropped it, or no
			// payslip of the last 12 months carries the Entgeltumwandlung any more.
			if keep[k] || (s.register == nil && p.Source == SourceRegister) || (s.kv == nil && p.Source == SourcePayroll) {
				continue
			}
			if p.userOwned() {
				// The person's Standmitteilung values or dismissal stay: the contract has ended
				// (job change, beitragsfrei), so no further contributions are projected.
				if p.MonthlyContribution != nil {
					p.MonthlyContribution = nil
					if err := updateProduct(ctx, tx, p); err != nil {
						return err
					}
					n++
				}
				continue
			}
			if err := deleteProduct(ctx, tx, p.ID); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func decEq(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// infoTasks keeps the «Renteninformation fällig» to-do: one per expected day, closed once a newer
// statement is in.
func (s *Service) infoTasks(ctx context.Context, sc scope.Scope, loc string, f facts, st InfoState, waiting int) (bool, error) {
	// Close the to-dos of every statement already followed by a newer one, and the first-time one.
	var infos []Statement
	for _, x := range f.statements {
		if x.counts() && x.Kind != KindVerlauf {
			infos = append(infos, x)
		}
	}
	slices.SortFunc(infos, func(a, b Statement) int { return a.IssuedOn.Compare(b.IssuedOn) })
	if len(infos) > 0 {
		if _, err := s.tasks.CloseTask(ctx, sc, infoKey(nil)); err != nil {
			return false, err
		}
	}
	for i := 0; i+1 < len(infos); i++ {
		for _, months := range []int{12, 36} {
			due := infos[i].IssuedOn.AddDate(0, months, 0)
			if _, err := s.tasks.CloseTask(ctx, sc, infoKey(&due)); err != nil {
				return false, err
			}
		}
	}
	if !f.profile.InfoReminder || st.Status != InfoDue {
		return false, nil
	}
	title, notes := infoTaskText(loc, st.Kind, dueOr(st.NextDue, s.today()), st.NextDue == nil, waiting < waitingMonths)
	due := s.today().AddDate(0, 0, 14)
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
		SourceKind: SubjectPerson, SourceID: sc.UserID, DedupeKey: infoKey(st.NextDue), Visibility: scope.Private})
	return created, err
}

func dueOr(t *time.Time, def time.Time) time.Time {
	if t == nil {
		return def
	}
	return *t
}

// kontenTask keeps one Kontenklärung to-do per set of findings: a changed set closes the old one
// and opens the next episode; no findings close it.
func (s *Service) kontenTask(ctx context.Context, tx pgx.Tx, sc scope.Scope, loc string, p Profile, g GapResult) (bool, error) {
	sig := g.Signature()
	if sig == p.kontenSig {
		return false, nil
	}
	if p.kontenSeq > 0 {
		if _, err := s.tasks.CloseTask(ctx, sc, kontenKey(p.kontenSeq)); err != nil {
			return false, err
		}
	}
	seq := p.kontenSeq
	created := false
	if sig != "" {
		seq++
		title, notes := kontenTaskText(loc, g.Findings)
		due := s.today().AddDate(0, 0, 30)
		var err error
		if _, created, err = s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			SourceKind: SubjectPerson, SourceID: sc.UserID, DedupeKey: kontenKey(seq), Visibility: scope.Private}); err != nil {
			return false, err
		}
	}
	return created, saveKonten(ctx, tx, sc, seq, sig)
}

func kontenKey(seq int) string { return fmt.Sprintf("pension.konten:%d", seq) }
