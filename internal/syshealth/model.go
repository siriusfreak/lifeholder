package syshealth

import (
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/events"
)

// Source keys.
const (
	SourceGmail      = "gmail"
	SourceDrive      = "drive"
	SourceCalendar   = "calendar"
	SourceBank       = "bank"
	SourceIBKR       = "ibkr"
	SourceDHL        = "dhl"
	SourceEmbeddings = "embeddings"
	SourceECB        = "ecb"
	SourceLLM        = "llm"
	SourceJobs       = "jobs"
)

// sourceDef is one source: the job kinds that are its syncs and how often it should succeed.
type sourceDef struct {
	Key   string
	Kinds []string
	// StaleAfter: a source whose last success is older is stale (0: no expectation, e.g. DHL
	// only polls while parcels are on the way).
	StaleAfter time.Duration
	// Integration: an outside service (its failures alert); the rest are internal jobs.
	Integration bool
	// PerMember: the source is a member's own connection (their Gmail, bank, broker). Its
	// household-wide fan-out jobs (mail.sync_all, drive.poll, …: unscoped, no user_id) only queue
	// the members' runs, so they are other background jobs: they neither keep the member's source
	// fresh nor show it to a spouse who has no such connection, nor alert them.
	PerMember bool
}

// sources in display order. Kinds not listed belong to the LLM source when they run on an LLM
// queue, else to the internal jobs.
var sources = []sourceDef{
	{Key: SourceGmail, Kinds: []string{"mail.sync_account", "mail.sync_all", "mail.backfill", "mail.extend_history",
		"mail.attachment", "gmail.label"}, StaleAfter: 12 * time.Hour, Integration: true, PerMember: true},
	{Key: SourceDrive, Kinds: []string{"drive.sync", "drive.poll"}, StaleAfter: 24 * time.Hour, Integration: true, PerMember: true},
	{Key: SourceCalendar, Kinds: []string{"calendar.sync", "calendar.poll"}, StaleAfter: 48 * time.Hour, Integration: true, PerMember: true},
	{Key: SourceBank, Kinds: []string{"finance.sync_account", "finance.sync_user", "finance.resync_user",
		"finance.periodic_sync", "finance.complete_link"}, StaleAfter: 72 * time.Hour, Integration: true, PerMember: true},
	{Key: SourceIBKR, Kinds: []string{"invest.ibkr_sync", "invest.ibkr_daily"}, StaleAfter: 72 * time.Hour, Integration: true, PerMember: true},
	{Key: SourceDHL, Kinds: []string{"shipments.track", "shipments.poll", "shipments.poll_user"}, Integration: true, PerMember: true},
	{Key: SourceEmbeddings, Kinds: []string{"search.embed", "search.embed_sweep"}},
	{Key: SourceECB, Kinds: []string{"fx.sync"}, StaleAfter: 4 * 24 * time.Hour, Integration: true},
	{Key: SourceLLM, Integration: true},
	{Key: SourceJobs},
}

var kindSource = func() map[string]string {
	m := map[string]string{}
	for _, s := range sources {
		for _, k := range s.Kinds {
			m[k] = s.Key
		}
	}
	return m
}()

// mappedKinds are the kinds of the named sources (sorted).
func mappedKinds() []string {
	out := make([]string, 0, len(kindSource))
	for k := range kindSource {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// llmQueues are River's LLM queues (platform/jobs QueueLLMLive, QueueLLMBulk).
var llmQueues = []string{"llm_live", "llm_bulk"}

// SourceOf classifies a job kind.
func SourceOf(kind, queue string) string {
	if s, ok := kindSource[kind]; ok {
		return s
	}
	for _, q := range llmQueues {
		if queue == q {
			return SourceLLM
		}
	}
	return SourceJobs
}

// sourceFor classifies one job: an unscoped (system) job of a per-member source is a background job.
func sourceFor(kind, queue string, system bool) string {
	src := SourceOf(kind, queue)
	if system && defOf(src).PerMember {
		return SourceJobs
	}
	return src
}

func defOf(key string) sourceDef {
	for _, s := range sources {
		if s.Key == key {
			return s
		}
	}
	return sourceDef{Key: key}
}

// Status of a source.
const (
	StatusOK      = "ok"
	StatusFailing = "failing"
	StatusStale   = "stale"
	StatusIdle    = "idle" // nothing ran in view
)

// alertAfter is how many failed attempts in a row (no success since) raise the alert.
const alertAfter = 3

// KindHealth is one job kind as the member's scan remembers it.
type KindHealth struct {
	Kind          string
	Source        string
	System        bool
	LastSuccessAt *time.Time
	LastFailureAt *time.Time
	// Failures: the failed attempts since the last success, summed over the kind's failing subjects
	// (a sync of account A succeeding does not hide account B failing).
	Failures  int
	LastError string
	// Subjects: per subject (the job args' account_id or connection_id, kept only as a hash and
	// never shown; "" for jobs without one) the same record; the kind's fields are derived from it.
	Subjects map[string]SubjectHealth
}

// SubjectHealth is one account's record within a kind.
type SubjectHealth struct {
	LastSuccessAt *time.Time `json:"s,omitempty"`
	LastFailureAt *time.Time `json:"f,omitempty"`
	Failures      int        `json:"n,omitempty"`
	LastError     string     `json:"e,omitempty"`
}

// failing reports whether the subject's latest outcome is a failure.
func (s SubjectHealth) failing() bool {
	return s.Failures > 0 && s.LastFailureAt != nil && (s.LastSuccessAt == nil || s.LastFailureAt.After(*s.LastSuccessAt))
}

// failing reports whether one of the kind's subjects is failing.
func (k KindHealth) failing() bool { return k.Failures > 0 }

// SourceHealth is one source on the page.
type SourceHealth struct {
	Key           string
	Status        string
	Integration   bool
	LastSuccessAt *time.Time
	LastFailureAt *time.Time
	// Failures: failed attempts since the last success (over the source's kinds).
	Failures  int
	LastError string
	Kinds     []KindHealth
	// Accounts / StaleAccounts: bank accounts in view and how many are stale (finance's feed
	// health, §9.24), the bank source only.
	Accounts      int
	StaleAccounts int
	Alerted       bool
}

// FailedJob is a job whose last attempt failed and that the caller may retry.
type FailedJob struct {
	ID          int64
	Kind        string
	Source      string
	State       string
	Attempt     int
	MaxAttempts int
	Error       string
	At          time.Time
	System      bool
}

// LLMHealth is the household's LLM spend and the visible LLM jobs' error rate.
type LLMHealth struct {
	Configured bool
	SpentToday float64
	LimitUSD   float64 // 0: no limit
	Days       []DaySpend
	// Calls / Errors over the last 24 h: finished LLM-queue jobs and failed attempts in view.
	Calls  int
	Errors int
}

// DaySpend is one day's estimated spend.
type DaySpend struct {
	Day string
	USD float64
}

// Overview is the page.
type Overview struct {
	CheckedAt  time.Time
	Sources    []SourceHealth
	FailedJobs []FailedJob
	LLM        LLMHealth
}

// Freshness is a source's stamp for other pages' headers.
type Freshness struct {
	Source        string
	Status        string
	LastSuccessAt *time.Time
}

// Event kinds and subjects.
const (
	KindSourceFailing = "syshealth.source_failing"
	KindUpdated       = "syshealth.updated"
	SubjectSource     = "syshealth_source"
	SubjectMember     = "syshealth_member"
)

// KindSpecs declares the module's events (private to the member, ids and enums only).
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindSourceFailing, SubjectKind: SubjectSource,
			Description: "a source of the member failed alertAfter times in a row (payload: the source key)"},
		{Kind: KindUpdated, SubjectKind: SubjectMember, Description: "the member's source health changed (no payload)"},
	}
}

// clip bounds an error class for storage.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}
