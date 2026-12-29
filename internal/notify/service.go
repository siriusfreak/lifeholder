package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Service holds the notification use cases.
type Service struct {
	db        ModuleDB
	jobs      JobClient
	sealer    Sealer
	sender    Sender
	policy    HostPolicy
	deadlines DeadlineSource
	subjects  SubjectReader
	agents    AgentRuns
	origin    string // PUBLIC_ORIGIN: deep links and feed URLs are absolute
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// vocab checks the channel kinds a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
}

// Retention of finished deliveries (the UI shows the latest few; dedupe keys are dated).
const deliveryRetention = 120 * 24 * time.Hour

// morningHour: due reminders are not sent before this local hour.
const morningHour = 8

// digestHour: the weekly digest goes out on Monday at this local hour (the card says 07:00).
const digestHour = 7

// now and today in the household's zone; today is a UTC-midnight calendar day like tasks' due days.
func (s *Service) now() time.Time { return s.clock.Now().In(s.loc) }

func (s *Service) today() time.Time {
	n := s.now()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func daysBetween(from, to time.Time) int { return int(day(to).Sub(day(from)).Hours() / 24) }

func (s *Service) link(path string) string { return strings.TrimRight(s.origin, "/") + path }

func channelAD(c Channel) crypto.AD {
	return crypto.AD{Table: "notify_channels", RowID: c.ID.String(), OwnerID: c.OwnerID, Purpose: "target"}
}

// Settings is everything the settings card shows.
type Settings struct {
	Prefs      Prefs
	Channels   []Channel
	Feeds      []Feed
	Deliveries []Delivery
}

// maxRecent bounds the delivery log in the settings card.
const maxRecent = 10

// Settings returns the caller's channels, preferences, feeds and latest deliveries.
func (s *Service) Settings(ctx context.Context, sc scope.Scope) (Settings, error) {
	var out Settings
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out.Prefs, err = getPrefs(ctx, tx); err != nil {
			return err
		}
		if out.Channels, err = listChannels(ctx, tx, false); err != nil {
			return err
		}
		if out.Feeds, err = listFeeds(ctx, tx); err != nil {
			return err
		}
		out.Deliveries, err = listDeliveries(ctx, tx, maxRecent)
		return err
	})
	return out, err
}

// SavePrefs stores the caller's preferences.
func (s *Service) SavePrefs(ctx context.Context, sc scope.Scope, p Prefs) (Prefs, error) {
	if p.LeadDays < 1 || p.LeadDays > 30 {
		return Prefs{}, fmt.Errorf("%w: lead_days must be 1..30", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return savePrefs(ctx, tx, p) })
	return p, err
}

func validLabel(l string) (string, error) {
	l = strings.TrimSpace(l)
	if l == "" || utf8.RuneCountInString(l) > maxLabel {
		return "", fmt.Errorf("%w: label", ErrInvalid)
	}
	return l, nil
}

func validDetail(d Detail) (Detail, error) {
	switch d {
	case "":
		return DetailFull, nil
	case DetailFull, DetailMinimal:
		return d, nil
	}
	return "", fmt.Errorf("%w: detail", ErrInvalid)
}

// CreateChannel adds a push target for the caller; the target is sealed before it is stored.
func (s *Service) CreateChannel(ctx context.Context, sc scope.Scope, n NewChannel) (Channel, error) {
	var err error
	if n.Label, err = validLabel(n.Label); err != nil {
		return Channel{}, err
	}
	if n.Detail, err = validDetail(n.Detail); err != nil {
		return Channel{}, err
	}
	if n.Quiet != nil && !n.Quiet.valid() {
		return Channel{}, fmt.Errorf("%w: quiet hours", ErrInvalid)
	}
	if err := s.checkKind(n.Kind); err != nil {
		return Channel{}, err
	}
	hint, err := s.policy.validateTarget(n.Kind, &n.Target)
	if err != nil {
		return Channel{}, err
	}
	plain, err := json.Marshal(n.Target)
	if err != nil {
		return Channel{}, err
	}
	id := uuid.New()
	sealed, err := s.sealer.Seal(plain, crypto.AD{Table: "notify_channels", RowID: id.String(), OwnerID: sc.UserID, Purpose: "target"})
	if err != nil {
		return Channel{}, err
	}
	var out Channel
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		n2, err := countChannels(ctx, tx)
		if err != nil {
			return err
		}
		if n2 >= maxChannels {
			return fmt.Errorf("%w: at most %d channels", ErrTooMany, maxChannels)
		}
		out, err = insertChannel(ctx, tx, id, n, hint, sealed)
		return err
	})
	return out, err
}

// UpdateChannel changes a channel's label, switch, detail and quiet hours.
func (s *Service) UpdateChannel(ctx context.Context, sc scope.Scope, id uuid.UUID, p ChannelPatch) (Channel, error) {
	var err error
	if p.Label, err = validLabel(p.Label); err != nil {
		return Channel{}, err
	}
	if p.Detail, err = validDetail(p.Detail); err != nil {
		return Channel{}, err
	}
	if p.Quiet != nil && !p.Quiet.valid() {
		return Channel{}, fmt.Errorf("%w: quiet hours", ErrInvalid)
	}
	var out Channel
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = updateChannel(ctx, tx, id, p)
		return err
	})
	return out, err
}

// DeleteChannel removes a channel (its deliveries go with it).
func (s *Service) DeleteChannel(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return deleteChannel(ctx, tx, id) })
}

// TestResult is the outcome of a test send.
type TestResult struct {
	Sent bool
	Code string
}

// TestChannel sends a test message at once (quiet hours do not apply to a test the person asked
// for) and records it as a delivery.
func (s *Service) TestChannel(ctx context.Context, sc scope.Scope, id uuid.UUID) (TestResult, error) {
	var ch Channel
	var locale string
	var deliveryID uuid.UUID
	now := s.now()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ch, err = getChannel(ctx, tx, id); err != nil {
			return err
		}
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		deliveryID, err = insertDelivery(ctx, tx, plannedDelivery{ChannelID: id, DedupeKey: "test:" + uuid.NewString(),
			Reason: ReasonTest, SendAfter: now})
		return err
	})
	if err != nil {
		return TestResult{}, err
	}
	m := inLocale(Message{Title: texts.Message("lifeholder_test").Pick(i18n.Locale(locale)),
		Body: texts.Message("notifications_work").Pick(i18n.Locale(locale)), Link: s.link("/settings"), Reason: ReasonTest}, locale)
	sendErr := s.deliver(ctx, ch, m)
	res := TestResult{Sent: sendErr == nil}
	status := StatusSent
	var sentAt *time.Time
	if sendErr != nil {
		res.Code, status = sendCode(sendErr), StatusFailed
	} else {
		sentAt = &now
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := finishDelivery(ctx, tx, deliveryID, status, res.Code, sentAt); err != nil {
			return err
		}
		return markChannel(ctx, tx, id, sentAt, res.Code)
	})
	return res, err
}

func sendCode(err error) string {
	var se *SendError
	if errors.As(err, &se) {
		return se.Code
	}
	if errors.Is(err, crypto.ErrOpen) {
		return "sealed_target"
	}
	return "error"
}

// deliver opens the channel's target and sends m.
func (s *Service) deliver(ctx context.Context, ch Channel, m Message) error {
	plain, err := s.sealer.Open(ch.sealed, channelAD(ch))
	if err != nil {
		return err
	}
	var t Target
	if err := json.Unmarshal(plain, &t); err != nil {
		return &SendError{Code: "sealed_target", Err: err}
	}
	if ch.Detail == DetailMinimal && m.Reason != ReasonTest && m.Reason != ReasonDigest {
		m.Title, m.Body = minimalMessage(localeOf(m))
		m.Due = nil
	}
	return s.sender.Send(ctx, ch.Kind, t, m)
}

// localeOf is carried on the message for the minimal text (set by compose).
func localeOf(m Message) string { return m.Locale() }

// --- calendar feeds ---

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// NewFeed is a created feed with its token (shown once).
type NewFeed struct {
	Feed  Feed
	Token string
	URL   string
}

// CreateFeed issues a calendar feed token for the caller.
func (s *Service) CreateFeed(ctx context.Context, sc scope.Scope, feed string) (NewFeed, error) {
	if feed != FeedMine && feed != FeedHousehold {
		return NewFeed{}, fmt.Errorf("%w: feed", ErrInvalid)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return NewFeed{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	var out NewFeed
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		n, err := countFeeds(ctx, tx)
		if err != nil {
			return err
		}
		if n >= maxFeeds {
			return fmt.Errorf("%w: at most %d feeds", ErrTooMany, maxFeeds)
		}
		out.Feed, err = insertFeed(ctx, tx, feed, hashToken(token), tail(token, 4))
		return err
	})
	out.Token, out.URL = token, s.FeedURL(token)
	return out, err
}

// FeedURL is the absolute feed address of a token.
func (s *Service) FeedURL(token string) string { return s.link("/ics/" + token + ".ics") }

// RevokeFeed revokes one of the caller's feeds; it answers 404 from then on.
func (s *Service) RevokeFeed(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return revokeFeed(ctx, tx, id, s.clock.Now()) })
}

// feedHorizon is how far ahead a calendar feed reaches (tasks' maximum).
const feedHorizon = 400

// Calendar renders the feed of token: ErrNotFound for an unknown, malformed or revoked token. The
// token is found on the system path (ids only); everything else is read in its owner's scope.
func (s *Service) Calendar(ctx context.Context, token string) ([]byte, error) {
	if !tokenPattern.MatchString(token) {
		return nil, ErrNotFound
	}
	var id uuid.UUID
	var sc scope.Scope
	err := s.db.AsSystem(ctx, "notify: calendar feed token lookup", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, owner_id, household_id FROM notify_ics_tokens
			WHERE token_hash = $1 AND revoked_at IS NULL`, hashToken(token)).Scan(&id, &sc.UserID, &sc.HouseholdID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var feed, locale string
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if feed, err = feedOf(ctx, tx, id, s.clock.Now()); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	list := s.deadlines.Deadlines
	if feed == FeedHousehold {
		list = s.deadlines.HouseholdDeadlines
	}
	ds, _, err := list(ctx, sc, feedHorizon)
	if err != nil {
		return nil, err
	}
	cal := Calendar{Name: texts.Message("lifeholder_my_deadlines").Pick(i18n.Locale(locale)), Stamp: s.clock.Now()}
	if feed == FeedHousehold {
		cal.Name = texts.Message("lifeholder_household_deadlines").Pick(i18n.Locale(locale))
	}
	for _, d := range ds {
		if d.Due == nil || (feed == FeedHousehold && d.Visibility != scope.Household) ||
			(feed == FeedMine && forOther(d.AssigneeID, sc.UserID)) {
			continue
		}
		cal.Events = append(cal.Events, CalEvent{UID: uidOf(d.Key), Day: *d.Due, Summary: deadlineLabel(locale, d),
			URL: s.link(deadlineLink(d))})
	}
	return cal.Render(), nil
}

// uidOf is a stable, opaque event UID (the key hashed, so a household calendar learns no ids).
func uidOf(key string) string {
	h := sha256.Sum256([]byte("lifeholder-ics:" + key))
	return fmt.Sprintf("%x@lifeholder", h[:16])
}

// --- planning ---

// plan stores the push for each channel (idempotent by dedupe key) and queues its send.
func (s *Service) plan(ctx context.Context, tx pgx.Tx, sc scope.Scope, channels []Channel, p plannedDelivery, earliest time.Time) (int, error) {
	n := 0
	if p.Hold && len(p.CauseKeys) > 0 {
		if hold := s.clock.Now().Add(mergeHold); hold.After(earliest) {
			earliest = hold
		}
	}
	for _, ch := range channels {
		p.ChannelID = ch.ID
		p.SendAfter = sendAfter(earliest, ch.Quiet, s.loc)
		p.MergedInto = uuid.Nil
		if len(p.CauseKeys) > 0 {
			// Serialises the planning of pushes about causes per channel: the routes of one chain
			// run as parallel jobs, and each must see the leader another one just stored.
			if err := lockMerge(ctx, tx, ch.ID); err != nil {
				return n, err
			}
		}
		if len(p.CauseKeys) > 0 && p.Hold {
			leader, err := mergeLeader(ctx, tx, ch.ID, p.CauseKeys, p.DedupeKey)
			if err != nil {
				return n, err
			}
			p.MergedInto = leader
		}
		id, err := insertDelivery(ctx, tx, p)
		if err != nil {
			return n, err
		}
		if id == uuid.Nil || p.MergedInto != uuid.Nil {
			continue // already planned, or merged into a push about the same cause
		}
		opts := SendArgs{}.InsertOpts()
		if p.SendAfter.After(s.clock.Now()) {
			opts.ScheduledAt = p.SendAfter
		}
		if _, err := s.jobs.InsertTx(ctx, tx, SendArgs{ScopedArgs: jobs.Scoped(sc), DeliveryID: id}, &opts); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// morning is now, or today's morningHour when it is earlier than that.
func (s *Service) morning() time.Time { return s.notBefore(morningHour) }

// notBefore is now, or today's hour:00 when it is earlier than that.
func (s *Service) notBefore(hour int) time.Time {
	now := s.now()
	m := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, s.loc)
	if now.Before(m) {
		return m
	}
	return now
}

// digestDay reports whether the weekly digest is due now: Monday from (just before) digestHour.
// The scheduled run lands there; a run on start only catches up a Monday run a restart missed,
// never sends the digest on another weekday.
func (s *Service) digestDay() bool {
	now := s.now()
	start := time.Date(now.Year(), now.Month(), now.Day(), digestHour, 0, 0, 0, s.loc).Add(-5 * time.Minute)
	return now.Weekday() == time.Monday && !now.Before(start)
}

func dueKey(reason Reason, itemKey string, due time.Time) string {
	prefix := "due:"
	if reason == ReasonDueToday {
		prefix = "due0:"
	}
	return prefix + itemKey + ":" + due.Format(time.DateOnly)
}

// dueReason is the reminder stage of a deadline due on due seen on today with lead days.
func dueReason(today, due time.Time, lead int) (Reason, bool) {
	switch n := daysBetween(today, due); {
	case n == 0:
		return ReasonDueToday, true
	case n > 0 && n <= lead:
		return ReasonDue, true
	}
	return "", false
}

// PlanDue plans the «due in N days» and «due today» reminders of the member's deadlines.
func (s *Service) PlanDue(ctx context.Context, sc scope.Scope) (int, error) {
	var prefs Prefs
	var channels []Channel
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if prefs, err = getPrefs(ctx, tx); err != nil {
			return err
		}
		channels, err = listChannels(ctx, tx, true)
		return err
	})
	if err != nil || !prefs.Due || len(channels) == 0 {
		return 0, err
	}
	ds, today, err := s.deadlines.Deadlines(ctx, sc, prefs.LeadDays)
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, d := range ds {
			if d.Due == nil || d.Snoozed || forOther(d.AssigneeID, sc.UserID) {
				continue
			}
			reason, ok := dueReason(today, *d.Due, prefs.LeadDays)
			if !ok {
				continue
			}
			due := day(*d.Due)
			k, err := s.plan(ctx, tx, sc, channels, plannedDelivery{DedupeKey: dueKey(reason, d.Key, due), Reason: reason,
				ItemKey: d.Key, DueOn: &due}, s.morning())
			if err != nil {
				return err
			}
			n += k
		}
		return pruneDeliveries(ctx, tx, s.clock.Now().Add(-deliveryRetention))
	})
	return n, err
}

// isoWeek names the week of t ("2026-W48").
func isoWeek(t time.Time) string {
	y, w := t.ISOWeek()
	return fmt.Sprintf("%d-W%02d", y, w)
}

// PlanDigest plans the member's weekly digest (once per ISO week).
func (s *Service) PlanDigest(ctx context.Context, sc scope.Scope) (int, error) {
	n := 0
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		prefs, err := getPrefs(ctx, tx)
		if err != nil || !prefs.Digest {
			return err
		}
		channels, err := listChannels(ctx, tx, true)
		if err != nil {
			return err
		}
		n, err = s.plan(ctx, tx, sc, channels, plannedDelivery{DedupeKey: "digest:" + isoWeek(s.today()), Reason: ReasonDigest}, s.notBefore(digestHour))
		return err
	})
	return n, err
}

// Allowlist are the event kinds that may push, each with the payload field that holds its due day
// (empty: none; the subject's due day wins). The contracts register (Kündigung, chased confirmation,
// charged after cancel), the purchases (refund not received) and the forecast («мало денег на
// счёте») already reach members as to-dos with a due day through tasks/port: they push as
// task.created and show in the digest and the feeds via the deadlines list, so none of their own
// kinds is listed. A warranty's end is no to-do yet (only the /warranty page): it would join by a
// to-do or an event with a due day. The bank feed guard (finance.balance_drift,
// sync_stale, sync_gap, debit_alert; §9.24) and health (§9.27) are deliberately absent: their
// seeded rules / tasks port create a to-do for every alert, which pushes as task.created with the
// to-do's due day; listing the raw kinds too would push each alert twice.
var Allowlist = map[string]string{
	"task.created":                  "",
	"tax.deadline_upcoming":         "due",
	"finance.consent_expiring":      "expires_at",
	"subscription.cancellation_due": "cancel_by",
	"subscription.price_changed":    "",
	"subscription.charge_missing":   "expected_on",
	"subscription.charged_twice":    "",
	// A plan an agent made in the background waits for the member (the subject reader opens only
	// those): «Агент подготовил N решений» and a link to the queue, nothing of the plan.
	"actions.proposed": "",
}

// subjectOf reads ev's subject in sc and marks it agent-made when the event comes from an executed
// plan of an agent; an agent-made subject's label is dropped here, so no push, digest line or
// mute suggestion can quote it.
func (s *Service) subjectOf(ctx context.Context, sc scope.Scope, ev events.Event) (Subject, bool, error) {
	sub, ok, err := s.subjects.Subject(ctx, sc, ev.SubjectKind, ev.SubjectID)
	if err != nil || !ok {
		return sub, ok, err
	}
	if run, found := strings.CutPrefix(ev.Origin, "action:"); found && !sub.ByAgent && s.agents != nil {
		if id, perr := uuid.Parse(run); perr == nil {
			if sub.ByAgent, err = s.agents.AgentMade(ctx, sc, id); err != nil {
				return Subject{}, false, err
			}
		}
	}
	if sub.ByAgent {
		sub.Label = ""
	}
	return sub, true, nil
}

// payloadDay reads a date or an RFC 3339 time from a payload field.
func payloadDay(payload json.RawMessage, field string, loc *time.Location) *time.Time {
	if field == "" || len(payload) == 0 {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return nil
	}
	v, _ := m[field].(string)
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		d := day(t.In(loc))
		return &d
	}
	return nil
}

// Route plans the push of an allowlisted event for the member sc: the event is read under RLS
// (a member who may not see it gets nothing), then its subject in the member's scope.
func (s *Service) Route(ctx context.Context, sc scope.Scope, eventID uuid.UUID) (int, error) {
	var prefs Prefs
	var channels []Channel
	var ev events.Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if prefs, err = getPrefs(ctx, tx); err != nil {
			return err
		}
		if channels, err = listChannels(ctx, tx, true); err != nil || len(channels) == 0 {
			return err
		}
		ev, err = events.Load(ctx, tx, eventID)
		return err
	})
	if errors.Is(err, events.ErrEventNotFound) {
		return 0, nil
	}
	if err != nil || len(channels) == 0 {
		return 0, err
	}
	dueField, ok := Allowlist[ev.Kind]
	if !ok || (ev.Kind == "task.created" && ev.Origin == "user" && ev.OwnerID == sc.UserID) {
		return 0, nil // a to-do the member just typed in needs no push to themselves
	}
	sub, ok, err := s.subjectOf(ctx, sc, ev)
	if err != nil || !ok || !sub.Open || forOther(sub.AssigneeID, sc.UserID) {
		return 0, err // a chore assigned to the other member is theirs to be told of
	}
	// An escalated to-do has no topic: it is never muted, offered for muting or given a mute button.
	topic := ""
	if !sub.High {
		topic = eventTopic(ev, sub)
	}
	var muted bool
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		muted, err = isMuted(ctx, tx, topic)
		return err
	}); err != nil || muted {
		return 0, err // the member muted this kind: the to-do stays, the push does not come
	}
	due := sub.Due
	if pd := payloadDay(ev.Payload, dueField, s.loc); pd != nil && (due == nil || ev.SubjectKind != "task") {
		due = pd
	}
	p := plannedDelivery{Reason: ReasonEvent, EventID: ev.ID, EventKind: ev.Kind, DueOn: due, Topic: topic,
		CauseKeys: causeKeys(ev, sub), Hold: !sub.High}
	earliest := s.clock.Now()
	if reason, near := s.nearTask(ev, due, prefs.LeadDays); near {
		// A task that is already due within the lead days: the due reminder, at once and under the
		// key the hourly scan uses, so it pushes exactly once.
		if !prefs.Due {
			return 0, nil
		}
		itemKey := "task:" + ev.SubjectID.String()
		p = plannedDelivery{Reason: reason, ItemKey: itemKey, DueOn: due, DedupeKey: dueKey(reason, itemKey, *due)}
		earliest = s.morning()
	} else {
		if !prefs.Events {
			return 0, nil
		}
		switch {
		case sub.SourceKind != "" && sub.SourceID != uuid.Nil && due != nil:
			p.DedupeKey = "dl:" + sub.SourceKind + ":" + sub.SourceID.String() + ":" + due.Format(time.DateOnly)
		case due != nil:
			p.DedupeKey = "dl:" + ev.SubjectKind + ":" + ev.SubjectID.String() + ":" + due.Format(time.DateOnly)
		default:
			p.DedupeKey = "ev:" + ev.ID.String()
		}
	}
	n := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		n, err = s.plan(ctx, tx, sc, channels, p, earliest)
		return err
	})
	return n, err
}

func (s *Service) nearTask(ev events.Event, due *time.Time, lead int) (Reason, bool) {
	if ev.SubjectKind != "task" || due == nil {
		return "", false
	}
	return dueReason(s.today(), *due, lead)
}

// --- sending ---

// Send sends one planned delivery after reading its subject again in the recipient's scope.
// last says whether this is the job's last attempt: a failure then is final.
func (s *Service) Send(ctx context.Context, sc scope.Scope, id uuid.UUID, last bool) error {
	var d Delivery
	var ch Channel
	var prefs Prefs
	var locale string
	var ev events.Event
	skip, evSkip := "", ""
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d, err = getDelivery(ctx, tx, id); err != nil {
			return err
		}
		if d.Status != StatusPending {
			return nil
		}
		if ch, err = getChannel(ctx, tx, d.ChannelID); err != nil {
			return err
		}
		if prefs, err = getPrefs(ctx, tx); err != nil {
			return err
		}
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		if d.Reason == ReasonEvent {
			ev, err = events.Load(ctx, tx, d.EventID)
			if errors.Is(err, events.ErrEventNotFound) {
				evSkip, err = "gone", nil
			}
		}
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return nil // deleted with its channel
	}
	if err != nil || d.Status != StatusPending {
		return err
	}
	switch {
	case skip != "":
	case !ch.Enabled:
		skip = "disabled"
	case d.Reason == ReasonEvent && !prefs.Events, (d.Reason == ReasonDue || d.Reason == ReasonDueToday) && !prefs.Due,
		d.Reason == ReasonDigest && !prefs.Digest:
		skip = "off"
	}
	// Quiet hours are checked again at send time: a retry, a late job or quiet hours set after
	// planning must not push into them. The delivery waits for their end (the test send is
	// synchronous and never comes here).
	if skip == "" {
		now := s.clock.Now()
		if until := sendAfter(now, ch.Quiet, s.loc); until.After(now) {
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return deferDelivery(ctx, tx, id, until) }); err != nil {
				return err
			}
			return &QuietError{Until: until}
		}
	}
	var m Message
	if skip == "" {
		m, skip, err = s.compose(ctx, sc, locale, d, ev, evSkip, ch.Detail == DetailMinimal)
		if err != nil {
			return err
		}
	}
	if skip != "" {
		return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return finishDelivery(ctx, tx, id, StatusSkipped, skip, nil) })
	}
	sendErr := s.deliver(ctx, ch, m)
	now := s.clock.Now()
	var se *SendError
	retry := errors.As(sendErr, &se) && se.Retry
	return errors.Join(s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		switch {
		case sendErr == nil:
			if err := finishDelivery(ctx, tx, id, StatusSent, "", &now); err != nil {
				return err
			}
			return markChannel(ctx, tx, ch.ID, &now, "")
		case retry && !last:
			return markChannel(ctx, tx, ch.ID, nil, sendCode(sendErr))
		default:
			if err := finishDelivery(ctx, tx, id, StatusFailed, sendCode(sendErr), nil); err != nil {
				return err
			}
			return markChannel(ctx, tx, ch.ID, nil, sendCode(sendErr))
		}
	}), retryErr(sendErr, retry && !last))
}

// QuietError is Send's answer for a push inside the channel's quiet hours: the delivery stays
// pending with send_after = Until, and the job is snoozed until then.
type QuietError struct{ Until time.Time }

func (e *QuietError) Error() string {
	return "notify: quiet hours until " + e.Until.Format(time.RFC3339)
}

func retryErr(err error, retry bool) error {
	if !retry {
		return nil
	}
	return jobs.Safe("notify: send failed, will retry ("+sendCode(err)+")", err)
}

// compose builds the message from what the recipient sees now; skip names why nothing is sent.
//
// An event push is about its group (calm.go): the first open member names it, the rest are counted.
// evSkip says why the delivery's own event cannot head it (gone).
func (s *Service) compose(ctx context.Context, sc scope.Scope, locale string, d Delivery, ev events.Event, evSkip string, minimal bool) (Message, string, error) {
	m := inLocale(Message{Reason: d.Reason, EventKind: d.EventKind}, locale)
	switch d.Reason {
	case ReasonEvent:
		h, skip, err := s.pickHeadline(ctx, sc, d, ev, evSkip)
		if err != nil || skip != "" {
			return m, skip, err
		}
		ev, sub := h.Event, h.Sub
		due := d.DueOn
		if ev.ID != d.EventID {
			due = payloadDay(ev.Payload, Allowlist[ev.Kind], s.loc)
		}
		if ev.SubjectKind == "task" || due == nil {
			due = sub.Due // a person may have moved it since
		}
		m.Title, m.Body, m.Due, m.Link = eventTitle(locale, ev.Kind, sub, ev.Payload), dueLine(locale, due), due, s.link(subjectLink(ev.SubjectKind))
		if more := moreLine(locale, h.More); more != "" {
			m.Body = strings.TrimSpace(m.Body + "\n" + more)
		}
		m.EventKind = ev.Kind
		if !sub.High {
			m.Topic = eventTopic(ev, sub)
		}
		if !minimal && m.Topic != "" {
			m.MuteLink = s.muteLink(m.Topic)
		}
	case ReasonDue, ReasonDueToday:
		if d.DueOn == nil {
			return m, "gone", nil
		}
		ds, today, err := s.deadlines.Deadlines(ctx, sc, min(max(daysBetween(s.today(), *d.DueOn), 1), feedHorizon))
		if err != nil {
			return m, "", err
		}
		i := slices.IndexFunc(ds, func(x Deadline) bool { return x.Key == d.ItemKey })
		switch {
		case i < 0:
			return m, "gone", nil
		case ds[i].Snoozed:
			return m, "snoozed", nil
		case forOther(ds[i].AssigneeID, sc.UserID):
			return m, "reassigned", nil
		case ds[i].Due == nil || !day(*ds[i].Due).Equal(day(*d.DueOn)):
			return m, "moved", nil
		}
		label := deadlineLabel(locale, ds[i])
		if n := daysBetween(today, *d.DueOn); n <= 0 {
			m.Title = texts.Message("today").Pick(i18n.Locale(locale)) + label
		} else {
			m.Title = label + " — " + inDays(locale, n)
		}
		m.Body, m.Due, m.Link = dueLine(locale, d.DueOn), d.DueOn, s.link(deadlineLink(ds[i]))
	case ReasonDigest:
		ds, today, err := s.deadlines.Deadlines(ctx, sc, 6)
		if err != nil {
			return m, "", err
		}
		var week, overdue []Deadline
		for _, x := range ds {
			if x.Due == nil || x.Snoozed || forOther(x.AssigneeID, sc.UserID) {
				continue
			}
			if x.Due.Before(today) {
				overdue = append(overdue, x)
			} else if daysBetween(today, *x.Due) <= 6 {
				week = append(week, x)
			}
		}
		m.Title, m.Body = digestText(locale, week, overdue, minimal)
		m.Link = s.link("/deadlines")
	default:
		return m, "unknown", nil
	}
	return m, "", nil
}

var _ river.JobArgs = SendArgs{}
