package tax

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Filed guard («изменено после подачи», ARCHITECTURE.md §9.56). Once a tax year is filed (filed,
// assessed or final), the state of every booking and document behind its tax items is kept the first
// time the guard sees it (tax_filed_snapshots); a later difference — a recategorised booking, a new
// tax tag, another amount, a document re-read, a record removed — is the finding R110 with the
// changes, until the record is back as it was (resolved) or the person dismisses it. A year opened
// again drops its baseline and its R110 findings. Runs on the change events of bookings, documents
// and the year, debounced, and nightly; reads no LLM.

// RuleFiledChanged is the guard's rule id; Evaluate never resolves its findings (resolveStale).
const RuleFiledChanged = "R110"

// Subject kinds the guard follows.
const (
	filedTransaction = "transaction"
	filedDocument    = "document"
)

// FiledRecord is a booking or document behind a tax item as the caller sees it.
type FiledRecord struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	// Shared: the record is visible to both members.
	Shared bool
	Label  string
	Fields map[string]string
}

// FiledEvidence reads bookings (finance/port.BookingStates) and documents by id in the caller's
// scope; adapted in main. kind is "transaction" or "document".
type FiledEvidence interface {
	FiledRecords(ctx context.Context, s scope.Scope, kind string, ids []uuid.UUID) ([]FiledRecord, error)
}

// WithFiledEvidence wires the guard's reader (nil turns the guard off).
func (s *Service) WithFiledEvidence(ev FiledEvidence) *Service {
	s.filed = ev
	return s
}

func init() {
	findingTexts[RuleFiledChanged] = texts{
		i18n.RU: text{"Изменено после подачи {year}: {subject}",
			"Год {year} уже подан, а запись за ним изменилась: {changes_ru}. Проверьте, нужна ли исправленная декларация " +
				"(§153 AO) или Einspruch; если изменение не влияет на налог — отклоните замечание."},
		i18n.EN: text{"Changed after filing {year}: {subject}",
			"The {year} return is filed, but a record behind it changed: {changes_en}. Check whether a corrected return " +
				"(§153 AO) or an Einspruch is needed; dismiss this if the change does not affect the tax."},
	}
	findingTexts[RuleFiledChanged+".removed"] = texts{
		i18n.RU: text{"Удалено после подачи {year}: {subject}",
			"Год {year} уже подан, а запись, на которую опирается пункт декларации, удалена или больше не видна. Проверьте пункт."},
		i18n.EN: text{"Removed after filing {year}: {subject}",
			"The {year} return is filed, but a record a return item relies on was removed or is no longer visible. Check the item."},
	}
}

var filedFieldNames = map[string][2]string{
	"date": {"дата", "date"}, "amount": {"сумма", "amount"}, "currency": {"валюта", "currency"},
	"account": {"счёт", "account"}, "category": {"категория", "category"}, "tax_tag": {"налоговая метка", "tax tag"},
	"split": {"разбивка", "split"}, "doc_type": {"тип документа", "document type"}, "total": {"сумма", "total"},
	"tax_category": {"налоговая категория", "tax category"}, "file": {"файл", "file"},
}

// filedChanges describes what differs, per language; "" when nothing does.
func filedChanges(before, after map[string]string) (ru, en string) {
	keys := slices.Sorted(maps.Keys(before))
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	var rs, es []string
	for _, k := range keys {
		b, a := before[k], after[k]
		if a == b {
			continue
		}
		name, ok := filedFieldNames[k]
		if !ok {
			name = [2]string{k, k}
		}
		if k == "file" || k == "split" || k == "account" {
			rs, es = append(rs, name[0]), append(es, name[1])
			continue
		}
		show := func(s string) string {
			if s == "" {
				return "—"
			}
			return s
		}
		rs = append(rs, fmt.Sprintf("%s %s → %s", name[0], show(b), show(a)))
		es = append(es, fmt.Sprintf("%s %s → %s", name[1], show(b), show(a)))
	}
	return strings.Join(rs, "; "), strings.Join(es, "; ")
}

func fieldsDigest(f map[string]string) string {
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(f)) {
		fmt.Fprintf(h, "%s=%s\x00", k, f[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

type filedSubject struct {
	kind string
	id   uuid.UUID
	// household: a household (non-rejected) tax item of the year relies on it.
	household bool
}

type filedSnapshot struct {
	kind string
	id   uuid.UUID
	vis  scope.Visibility
	mine bool
	// recordOwner owns the booking or document (not necessarily who took the snapshot).
	recordOwner uuid.UUID
	fields      map[string]string
}

type filedYear struct {
	id     uuid.UUID
	year   int
	status YearStatus
}

// GuardStats counts what one guard run did.
type GuardStats struct {
	Years, Baselined, Open, Resolved int
}

// GuardFiled runs the guard for every tax year the caller sees.
func (s *Service) GuardFiled(ctx context.Context, sc scope.Scope) (GuardStats, error) {
	var st GuardStats
	if s.filed == nil {
		return st, nil
	}
	var years []filedYear
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if years, err = listFiledYears(ctx, tx); err != nil {
			return err
		}
		// Open years: no baseline, no R110 of the caller.
		for _, y := range years {
			if y.status != StatusOpen {
				continue
			}
			if err := deleteFiledSnapshots(ctx, tx, y.id); err != nil {
				return err
			}
			n, err := resolveRule(ctx, tx, y.id, RuleFiledChanged, nil)
			if err != nil {
				return err
			}
			st.Resolved += n
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	for _, y := range years {
		if y.status == StatusOpen {
			continue
		}
		st.Years++
		if err := s.guardYear(ctx, sc, y, &st); err != nil {
			return st, err
		}
	}
	return st, nil
}

func (s *Service) guardYear(ctx context.Context, sc scope.Scope, y filedYear, st *GuardStats) error {
	var subjects []filedSubject
	snaps := map[string]filedSnapshot{}
	key := func(kind string, id uuid.UUID) string { return kind + ":" + id.String() }
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if subjects, err = listFiledSubjects(ctx, tx, y.id); err != nil {
			return err
		}
		return eachFiledSnapshot(ctx, tx, y.id, func(sn filedSnapshot) {
			// A household snapshot wins over a private one of the same record.
			if prev, ok := snaps[key(sn.kind, sn.id)]; ok && prev.vis == scope.Household {
				return
			}
			snaps[key(sn.kind, sn.id)] = sn
		})
	})
	if err != nil {
		return err
	}
	// The records as the caller sees them now (outside the transaction: the readers open their own).
	records := map[string]FiledRecord{}
	for _, kind := range []string{filedTransaction, filedDocument} {
		var ids []uuid.UUID
		for _, fs := range subjects {
			if fs.kind == kind {
				ids = append(ids, fs.id)
			}
		}
		for _, sn := range snaps {
			if sn.kind == kind && !slices.Contains(ids, sn.id) {
				ids = append(ids, sn.id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		rs, err := s.filed.FiledRecords(ctx, sc, kind, ids)
		if err != nil {
			return fmt.Errorf("tax: filed guard: %w", err)
		}
		for _, r := range rs {
			records[key(kind, r.ID)] = r
		}
	}
	now := s.clock.Now()
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var seen []uuid.UUID
		for _, fs := range subjects {
			rec, visible := records[key(fs.kind, fs.id)]
			sn, have := snaps[key(fs.kind, fs.id)]
			if !have {
				if !visible {
					continue
				}
				vis := scope.Private
				if fs.household && rec.Shared {
					vis = scope.Household
				}
				raw, err := json.Marshal(rec.Fields)
				if err != nil {
					return err
				}
				n, err := insertFiledSnapshot(ctx, tx, sc, vis, y.id, fs, rec.OwnerID, raw)
				if err != nil {
					return err
				}
				st.Baselined += n
				continue
			}
			if !visible && sn.recordOwner != sc.UserID {
				// The spouse's record the caller no longer sees: removed, or made private by its owner.
				// Only the owner's run can tell, so the caller leaves its findings as they are.
				ids, err := openFiledFindings(ctx, tx, y.id, fs)
				if err != nil {
					return err
				}
				seen = append(seen, ids...)
				continue
			}
			// A finding names the record and its values: shared only while the record itself is (a
			// household baseline of a record its owner has since made private gives a private finding).
			private := sn.vis == scope.Private || (visible && !rec.Shared)
			d := Draft{RuleID: RuleFiledChanged, Severity: SevWarn, Form: FormMain, Private: private,
				Params: map[string]string{"year": fmt.Sprint(y.year)}}
			if !visible {
				d.Variant, d.Key = "removed", fs.kind+":"+fs.id.String()+":removed"
				d.Params["subject"] = fs.kind
			} else {
				ru, en := filedChanges(sn.fields, rec.Fields)
				if ru == "" {
					continue
				}
				d.Key = fs.kind + ":" + fs.id.String() + ":" + fieldsDigest(rec.Fields)
				d.Params["subject"], d.Params["changes_ru"], d.Params["changes_en"] = rec.Label, ru, en
			}
			f, created, err := upsertFinding(ctx, tx, sc, y.id, d, now)
			if err != nil {
				return err
			}
			if f.ID == uuid.Nil {
				continue
			}
			seen = append(seen, f.ID)
			if created {
				st.Open++
				if err := s.publish(ctx, tx, sc, KindFindingCreated, SubjectFinding, f.ID, f.Visibility, "system",
					fmt.Appendf(nil, `{"rule_id":%q,"severity":%q,"tax_year_id":%q}`, PublicRuleID(f.RuleID), f.Severity, y.id)); err != nil {
					return err
				}
			}
		}
		n, err := resolveRule(ctx, tx, y.id, RuleFiledChanged, seen)
		st.Resolved += n
		return err
	})
}

// ---- jobs and events ----

// filedDebounce lets a burst of changes (a bulk edit, a sync) collapse into one run.
const filedDebounce = time.Minute

// FiledGuardArgs runs the guard for one member.
type FiledGuardArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (FiledGuardArgs) Kind() string { return "tax.filed_guard" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (FiledGuardArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a FiledGuardArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// FiledGuardWorker runs FiledGuardArgs.
type FiledGuardWorker struct {
	river.WorkerDefaults[FiledGuardArgs]
	svc *Service
}

// NewFiledGuardWorker builds the worker.
func NewFiledGuardWorker(svc *Service) *FiledGuardWorker { return &FiledGuardWorker{svc: svc} }

// Timeout implements river.Worker.
func (w *FiledGuardWorker) Timeout(*river.Job[FiledGuardArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *FiledGuardWorker) Work(ctx context.Context, _ *river.Job[FiledGuardArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if _, err := w.svc.GuardFiled(ctx, sc); err != nil {
		return jobs.Safe("tax filed guard failed", err)
	}
	return nil
}

// FiledGuardAllArgs is the nightly fan-out.
type FiledGuardAllArgs struct{}

// Kind implements river.JobArgs.
func (FiledGuardAllArgs) Kind() string { return "tax.filed_guard_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (FiledGuardAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// FiledGuardAllWorker queues one guard run per member of a household with a filed year (ids and the
// year status only on the system path, §9.1).
type FiledGuardAllWorker struct {
	river.WorkerDefaults[FiledGuardAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewFiledGuardAllWorker builds the worker.
func NewFiledGuardAllWorker(db SystemDB, ins jobs.ManyInserter) *FiledGuardAllWorker {
	return &FiledGuardAllWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *FiledGuardAllWorker) Work(ctx context.Context, _ *river.Job[FiledGuardAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: nightly filed guard per member with a filed year",
		fanOutFiledMembersSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return FiledGuardArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicFiledGuard runs the fan-out nightly and once at start (bounded: one run per member of a
// household with a filed year; no LLM; dismissed findings stay dismissed).
func PeriodicFiledGuard() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return FiledGuardAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// FiledGuardHandler queues the actor's guard run when a booking, a document, a tax item or a year
// changes and the actor sees a filed year (or the year itself changed: a year opened again drops its
// baseline, so then every member of the household runs).
type FiledGuardHandler struct {
	db  DB
	ins JobClient
	now func() time.Time
}

var _ events.Handler = (*FiledGuardHandler)(nil)

// Name implements events.Handler.
func (h *FiledGuardHandler) Name() string { return "tax_filed_guard" }

// filedGuardFollows reports whether an event kind can change what the guard compares.
func filedGuardFollows(kind string) bool {
	switch kind {
	case evFinanceCategorized, "finance.cash_updated", "finance.transaction_lock_changed", "finance.account_updated",
		evDocumentExtracted, evDocumentUpdated, evDocumentDeleted, KindYearUpdated, KindItemChanged:
		return true
	}
	return false
}

// HandleEvent implements events.Handler.
func (h *FiledGuardHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if !filedGuardFollows(e.Kind) || h.ins == nil {
		return nil
	}
	sc := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if e.Kind != KindYearUpdated {
			any, err := anyFiledYear(ctx, tx)
			if err != nil {
				return err
			}
			if !any {
				return nil
			}
		}
		members := []uuid.UUID{sc.UserID}
		if e.Kind == KindYearUpdated {
			// A year opened again drops the baseline: each member's run clears their own private
			// snapshots, so both run (else the spouse's stale baseline outlives a refiling).
			others, err := otherMembers(ctx, tx, sc.UserID)
			if err != nil {
				return err
			}
			members = append(members, others...)
		}
		for _, m := range members {
			args := FiledGuardArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: m, HouseholdID: sc.HouseholdID})}
			if err := queueDebounced(ctx, h.ins, tx, args, filedDebounce, h.now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// FiledGuardHandler is the guard's event handler (main adds it to the dispatcher).
func (m *Module) FiledGuardHandler() events.Handler {
	return &FiledGuardHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}
