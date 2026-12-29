package notify

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Calm mode (research3 backlog 15): pushes about one cause merge into one, and a member mutes an
// alert kind, or is offered to after dismissing every to-do of that kind.
//
// Merging. Every event push carries cause keys: the event chain's correlation id ("corr:<id>": one
// failed debit that fires the feed guard, the forecast and a dunning to-do is one chain) and the
// record a to-do is about ("src:<kind>:<id>": a subscription event and the to-do made from it). A push
// planned while one of the same channel with an overlapping key is pending or was sent within
// mergeWindow is not sent on its own: it is stored skipped/merged under that leader. A leader waits
// mergeHold before it goes out (escalated to-dos do not wait), so the rest of a chain can join it,
// and says «+N more about the same» when it is sent. When the leader's own subject is done or gone
// by then, the first open member of the group takes its place.
//
// Muting. Topic names the kind of a push: the event kind, or "task.<producer>" for a to-do another
// module made (TaskTopic). A muted topic plans no push and skips one already planned; the to-do
// itself stays in the lists, the digest and the calendar feeds. The hourly scan records what became
// of the to-dos pushes announced (done, dismissed, gone); a topic whose last minDismissed or more
// were all dismissed and none done within suggestWindow is suggested for muting, until the member
// mutes it or declines.

const (
	mergeWindow   = 30 * time.Minute
	mergeHold     = 2 * time.Minute
	suggestWindow = 90 * 24 * time.Hour
	minDismissed  = 3
	// outcomeBatch bounds how many announced to-dos the hourly scan reads again per member.
	outcomeBatch = 50
	// maxGroup bounds how many merged pushes a leader reads again when it is sent.
	maxGroup = 20
	maxMutes = 100
)

// Mute states.
const (
	MuteMuted    = "muted"
	MuteDeclined = "declined"
)

// Mute is a member's decision about a topic.
type Mute struct {
	Topic     string
	State     string
	Example   string // the latest announced subject's label, as the member sees it now
	UpdatedAt time.Time
}

// MuteSuggestion is a topic the member dismissed every time.
type MuteSuggestion struct {
	Topic     string
	Dismissed int
	Example   string
}

var (
	topicRe   = regexp.MustCompile(`^[a-z0-9_.]{1,80}$`)
	segmentRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	hexish    = regexp.MustCompile(`^[0-9a-f-]{8,}$`)
)

// ValidTopic reports whether t can name a topic.
func ValidTopic(t string) bool { return topicRe.MatchString(t) }

// TaskTopic names the kind of a to-do: its producer's dedupe-key prefix ("finance.debit_alert:…" →
// task.finance.debit_alert; ids, dates and numbers dropped), else its source kind, else how it was
// made (task.user for one a member typed, task.action for an approved proposal).
func TaskTopic(dedupeKey, sourceKind, origin string) string {
	var parts []string
	head, _, _ := strings.Cut(strings.ToLower(dedupeKey), ":")
	for seg := range strings.SplitSeq(head, ".") {
		seg = strings.ReplaceAll(seg, "-", "_")
		if segmentRe.MatchString(seg) && !hexish.MatchString(seg) {
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 && segmentRe.MatchString(sourceKind) {
		parts = []string{sourceKind}
	}
	if len(parts) == 0 {
		switch origin {
		case "user", "action":
			parts = []string{origin}
		default:
			return "task"
		}
	}
	t := "task." + strings.Join(parts, ".")
	if len(t) > 80 {
		t = strings.TrimRight(t[:80], ".")
	}
	return t
}

// eventTopic is the topic of an event push.
func eventTopic(ev events.Event, sub Subject) string {
	if ev.Kind == "task.created" {
		if ValidTopic(sub.Topic) {
			return sub.Topic
		}
		return "task"
	}
	return ev.Kind
}

// causeKeys are the roots an event push shares with others.
func causeKeys(ev events.Event, sub Subject) []string {
	corr := ev.CorrelationID
	if corr == uuid.Nil {
		corr = ev.ID
	}
	keys := []string{"corr:" + corr.String()}
	switch {
	case sub.SourceKind != "" && sub.SourceID != uuid.Nil:
		keys = append(keys, "src:"+sub.SourceKind+":"+sub.SourceID.String())
	case ev.SubjectKind != "task":
		keys = append(keys, "src:"+ev.SubjectKind+":"+ev.SubjectID.String())
	}
	return keys
}

// DeadlineCause is the digest's grouping key of a to-do about a record.
func DeadlineCause(sourceKind string, sourceID uuid.UUID) string {
	if sourceKind == "" || sourceID == uuid.Nil {
		return ""
	}
	return "src:" + sourceKind + ":" + sourceID.String()
}

// muteLink is the in-app page that mutes topic in one tap (the settings card asks once more).
func (s *Service) muteLink(topic string) string {
	return s.link("/settings?mute=" + topic + "#notifications")
}

// --- store ---

// lockMerge holds the channel's merge lock until the transaction ends (pushes of one owner and
// channel are planned one at a time; others are not held up).
func lockMerge(ctx context.Context, tx pgx.Tx, channel uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('notify.merge:' || $1::text, 0))`, channel)
	return err
}

// mergeLeader finds the push of channel a new one with keys joins: pending, or sent within the
// window, not itself merged.
func mergeLeader(ctx context.Context, tx pgx.Tx, channel uuid.UUID, keys []string, dedupe string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM notify_deliveries
		WHERE owner_id = lh_user_id() AND channel_id = $1 AND reason = 'event' AND merged_into IS NULL
		  AND cause_keys && $2 AND dedupe_key <> $3 AND created_at > now() - $4::interval
		  AND status IN ('pending', 'sent')
		ORDER BY created_at, id LIMIT 1`, channel, keys, dedupe, fmt.Sprintf("%d seconds", int(mergeWindow.Seconds()))).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// groupMember is one push merged into a leader.
type groupMember struct {
	EventID uuid.UUID
	Topic   string
}

func listGroup(ctx context.Context, tx pgx.Tx, leader uuid.UUID) ([]groupMember, error) {
	rows, err := tx.Query(ctx, `SELECT event_id, COALESCE(topic, '') FROM notify_deliveries
		WHERE owner_id = lh_user_id() AND merged_into = $1 AND event_id IS NOT NULL
		ORDER BY created_at, id LIMIT $2`, leader, maxGroup)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (groupMember, error) {
		var g groupMember
		err := r.Scan(&g.EventID, &g.Topic)
		return g, err
	})
}

func mutedTopics(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT topic FROM notify_mutes WHERE owner_id = lh_user_id() AND state = 'muted'`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(list))
	for _, t := range list {
		out[t] = true
	}
	return out, err
}

func isMuted(ctx context.Context, tx pgx.Tx, topic string) (bool, error) {
	if topic == "" {
		return false, nil
	}
	var muted bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notify_mutes WHERE owner_id = lh_user_id()
		AND topic = $1 AND state = 'muted')`, topic).Scan(&muted)
	return muted, err
}

func listMutes(ctx context.Context, tx pgx.Tx) ([]Mute, error) {
	rows, err := tx.Query(ctx, `SELECT topic, state, updated_at FROM notify_mutes WHERE owner_id = lh_user_id()
		ORDER BY state DESC, updated_at DESC, topic LIMIT $1`, maxMutes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Mute, error) {
		var m Mute
		err := r.Scan(&m.Topic, &m.State, &m.UpdatedAt)
		return m, err
	})
}

// suggestionRows are topics with at least minDismissed dismissed and no done to-do in the window,
// without a decision yet; latest is the newest announced event of the topic (for its example).
type suggestionRow struct {
	Topic     string
	Dismissed int
	Latest    uuid.UUID
}

func listSuggestions(ctx context.Context, tx pgx.Tx) ([]suggestionRow, error) {
	rows, err := tx.Query(ctx, `SELECT d.topic,
			count(DISTINCT d.event_id) FILTER (WHERE d.outcome = 'dismissed'),
			(array_agg(d.event_id ORDER BY d.created_at DESC))[1]
		FROM notify_deliveries d
		WHERE d.owner_id = lh_user_id() AND d.reason = 'event' AND d.topic IS NOT NULL AND d.event_id IS NOT NULL
		  AND d.created_at > now() - $1::interval
		  AND NOT EXISTS (SELECT 1 FROM notify_mutes m WHERE m.owner_id = d.owner_id AND m.topic = d.topic)
		GROUP BY d.topic
		HAVING count(DISTINCT d.event_id) FILTER (WHERE d.outcome = 'dismissed') >= $2
		   AND count(*) FILTER (WHERE d.outcome = 'done') = 0
		ORDER BY 2 DESC, 1 LIMIT 10`, fmt.Sprintf("%d seconds", int(suggestWindow.Seconds())), minDismissed)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (suggestionRow, error) {
		var x suggestionRow
		err := r.Scan(&x.Topic, &x.Dismissed, &x.Latest)
		return x, err
	})
}

// latestEvent is the newest announced event of topic (uuid.Nil when none is kept).
func latestEvent(ctx context.Context, tx pgx.Tx, topic string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT event_id FROM notify_deliveries WHERE owner_id = lh_user_id()
		AND topic = $1 AND event_id IS NOT NULL ORDER BY created_at DESC, id LIMIT 1`, topic).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// --- use cases ---

// SetMute records the caller's decision about a topic (muted or declined).
func (s *Service) SetMute(ctx context.Context, sc scope.Scope, topic, state string) (Mute, error) {
	if !ValidTopic(topic) {
		return Mute{}, fmt.Errorf("%w: topic", ErrInvalid)
	}
	if state != MuteMuted && state != MuteDeclined {
		return Mute{}, fmt.Errorf("%w: state", ErrInvalid)
	}
	m := Mute{Topic: topic, State: state}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notify_mutes WHERE owner_id = lh_user_id() AND topic <> $1`,
			topic).Scan(&n); err != nil {
			return err
		}
		if n >= maxMutes {
			return fmt.Errorf("%w: at most %d muted topics", ErrTooMany, maxMutes)
		}
		return tx.QueryRow(ctx, `INSERT INTO notify_mutes (owner_id, household_id, topic, state)
			VALUES (lh_user_id(), lh_household_id(), $1, $2)
			ON CONFLICT (owner_id, topic) DO UPDATE SET state = EXCLUDED.state
			RETURNING updated_at`, topic, state).Scan(&m.UpdatedAt)
	})
	return m, err
}

// ClearMute forgets the caller's decision about a topic (unmutes it; a declined suggestion may
// come back).
func (s *Service) ClearMute(ctx context.Context, sc scope.Scope, topic string) error {
	if !ValidTopic(topic) {
		return fmt.Errorf("%w: topic", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM notify_mutes WHERE owner_id = lh_user_id() AND topic = $1`, topic)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Calm is the mute part of the settings card.
type Calm struct {
	Mutes       []Mute
	Suggestions []MuteSuggestion
}

// CalmSettings lists the caller's decisions and suggestions, each with an example label read now
// in the caller's scope (a subject the caller no longer sees gives none).
func (s *Service) CalmSettings(ctx context.Context, sc scope.Scope) (Calm, error) {
	var out Calm
	var rows []suggestionRow
	latest := map[string]uuid.UUID{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out.Mutes, err = listMutes(ctx, tx); err != nil {
			return err
		}
		for _, m := range out.Mutes {
			if m.State != MuteMuted || len(latest) >= 10 {
				continue
			}
			if latest[m.Topic], err = latestEvent(ctx, tx, m.Topic); err != nil {
				return err
			}
		}
		rows, err = listSuggestions(ctx, tx)
		return err
	})
	if err != nil {
		return Calm{}, err
	}
	for i, m := range out.Mutes {
		if id := latest[m.Topic]; id != uuid.Nil {
			out.Mutes[i].Example = s.exampleLabel(ctx, sc, id)
		}
	}
	for _, r := range rows {
		out.Suggestions = append(out.Suggestions, MuteSuggestion{Topic: r.Topic, Dismissed: r.Dismissed,
			Example: s.exampleLabel(ctx, sc, r.Latest)})
	}
	return out, nil
}

// exampleLabel is the label of an event's subject as sc sees it now ("" when it cannot).
func (s *Service) exampleLabel(ctx context.Context, sc scope.Scope, eventID uuid.UUID) string {
	var ev events.Event
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ev, err = events.Load(ctx, tx, eventID)
		return err
	}); err != nil {
		return ""
	}
	sub, ok, err := s.subjectOf(ctx, sc, ev)
	if err != nil || !ok {
		return ""
	}
	return sub.Label
}

// ResolveOutcomes records what became of the to-dos the member's recent pushes announced (the
// newest outcomeBatch still open ones are read again each run). It returns how many it settled.
func (s *Service) ResolveOutcomes(ctx context.Context, sc scope.Scope) (int, error) {
	var ids []uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT event_id FROM notify_deliveries
			WHERE owner_id = lh_user_id() AND reason = 'event' AND event_kind = 'task.created'
			  AND topic IS NOT NULL AND outcome IS NULL AND event_id IS NOT NULL
			  AND (status = 'sent' OR status_code = 'merged') AND created_at > now() - $1::interval
			GROUP BY event_id ORDER BY max(created_at) DESC LIMIT $2`,
			fmt.Sprintf("%d seconds", int(suggestWindow.Seconds())), outcomeBatch)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		outcome, err := s.outcomeOf(ctx, sc, id)
		if err != nil {
			return n, err
		}
		if outcome == "" {
			continue
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE notify_deliveries SET outcome = $2
				WHERE owner_id = lh_user_id() AND event_id = $1 AND outcome IS NULL`, id, outcome)
			return err
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// outcomeOf reads an announced to-do again: "" while it is open.
func (s *Service) outcomeOf(ctx context.Context, sc scope.Scope, eventID uuid.UUID) (string, error) {
	var ev events.Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ev, err = events.Load(ctx, tx, eventID)
		return err
	})
	if errors.Is(err, events.ErrEventNotFound) {
		return "gone", nil
	}
	if err != nil {
		return "", err
	}
	sub, ok, err := s.subjectOf(ctx, sc, ev)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return "gone", nil
	case sub.Dismissed && sub.ClosedBy == sc.UserID:
		return "dismissed", nil
	case sub.Dismissed:
		return "gone", nil // closed by a sync or the other member: not the member's choice
	case !sub.Open:
		return "done", nil
	}
	return "", nil
}

// headline picks what a leader's push is about when it is sent: the first member of its group
// (the leader's own event first) whose subject is still open, visible, for this member and not
// muted, and how many more of the group are; skip names why nothing is sent.
type headline struct {
	Event events.Event
	Sub   Subject
	More  int
}

func (s *Service) pickHeadline(ctx context.Context, sc scope.Scope, d Delivery, leader events.Event, leaderSkip string) (headline, string, error) {
	var group []groupMember
	var muted map[string]bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if group, err = listGroup(ctx, tx, d.ID); err != nil {
			return err
		}
		muted, err = mutedTopics(ctx, tx)
		return err
	})
	if err != nil {
		return headline{}, "", err
	}
	var h headline
	found := false
	skip := leaderSkip
	consider := func(ev events.Event, topic string) (string, error) {
		if muted[topic] {
			return "muted", nil
		}
		sub, ok, err := s.subjectOf(ctx, sc, ev)
		switch {
		case err != nil:
			return "", err
		case !ok:
			return "gone", nil
		case !sub.Open:
			return "done", nil
		case forOther(sub.AssigneeID, sc.UserID):
			return "reassigned", nil
		}
		if !found {
			h, found = headline{Event: ev, Sub: sub}, true
		} else {
			h.More++
		}
		return "", nil
	}
	if leaderSkip == "" {
		why, err := consider(leader, d.Topic)
		if err != nil {
			return headline{}, "", err
		}
		if why != "" {
			skip = why
		}
	}
	for _, g := range group {
		var ev events.Event
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			ev, err = events.Load(ctx, tx, g.EventID)
			return err
		})
		if errors.Is(err, events.ErrEventNotFound) {
			continue
		}
		if err != nil {
			return headline{}, "", err
		}
		if _, err := consider(ev, g.Topic); err != nil {
			return headline{}, "", err
		}
	}
	if !found {
		return headline{}, skip, nil
	}
	return h, "", nil
}

// moreLine says how many more pushes this one stands for.
func moreLine(locale string, n int) string {
	if n <= 0 {
		return ""
	}
	return texts.Message("d_more_about_the_same").Sprintf(n).Pick(i18n.Locale(locale))
}
