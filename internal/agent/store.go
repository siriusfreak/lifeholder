package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. Sessions and messages are private-only, so RLS alone limits
// every statement to the caller's own conversations.

const sessionColumns = `id, title, summary, summarized_seq, touched_private, last_message_at, created_at`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.Title, &s.Summary, &s.SummarizedSeq, &s.TouchedPrivate, &s.LastMessageAt, &s.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return s, err
}

func insertSession(ctx context.Context, tx pgx.Tx, sc scope.Scope, title string) (Session, error) {
	return scanSession(tx.QueryRow(ctx, `INSERT INTO chat_sessions (owner_id, household_id, title)
		VALUES ($1, $2, $3) RETURNING `+sessionColumns, sc.UserID, sc.HouseholdID, title))
}

func getSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Session, error) {
	q := `SELECT ` + sessionColumns + ` FROM chat_sessions WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSession(tx.QueryRow(ctx, q, id))
}

func listSessions(ctx context.Context, tx pgx.Tx, limit int) ([]Session, error) {
	rows, err := tx.Query(ctx, `SELECT `+sessionColumns+` FROM chat_sessions
		ORDER BY COALESCE(last_message_at, created_at) DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func renameSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, title string) (Session, error) {
	return scanSession(tx.QueryRow(ctx, `UPDATE chat_sessions SET title = $2 WHERE id = $1 RETURNING `+sessionColumns, id, title))
}

func deleteSession(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM chat_sessions WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// touchSession records a new message (and, once set, that the conversation read private records).
func touchSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, touchedPrivate bool) error {
	_, err := tx.Exec(ctx, `UPDATE chat_sessions SET last_message_at = now(), touched_private = touched_private OR $2
		WHERE id = $1`, id, touchedPrivate)
	return err
}

func setSummary(ctx context.Context, tx pgx.Tx, id uuid.UUID, summary string, throughSeq int64) error {
	_, err := tx.Exec(ctx, `UPDATE chat_sessions SET summary = $2, summarized_seq = $3 WHERE id = $1 AND summarized_seq < $3`,
		id, summary, throughSeq)
	return err
}

const messageColumns = `id, session_id, seq, role, content, tool_calls, citations, proposals, status,
	COALESCE(error_code, ''), COALESCE(model, ''), created_at`

func scanMessage(row pgx.Row) (Message, error) {
	var m Message
	var role, status string
	var calls, cites, props []byte
	err := row.Scan(&m.ID, &m.SessionID, &m.Seq, &role, &m.Content, &calls, &cites, &props, &status, &m.ErrorCode, &m.Model, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	m.Role, m.Status = Role(role), Status(status)
	if err := errors.Join(json.Unmarshal(calls, &m.ToolCalls), json.Unmarshal(cites, &m.Citations), json.Unmarshal(props, &m.Proposals)); err != nil {
		return Message{}, err
	}
	return m, nil
}

// insertMessage appends m to its session with the next sequence number. The caller holds the
// session row lock, which serialises appends.
func insertMessage(ctx context.Context, tx pgx.Tx, sc scope.Scope, m Message) (Message, error) {
	calls, err := json.Marshal(nonNil(m.ToolCalls))
	if err != nil {
		return Message{}, err
	}
	cites, err := json.Marshal(nonNil(m.Citations))
	if err != nil {
		return Message{}, err
	}
	props, err := json.Marshal(nonNil(m.Proposals))
	if err != nil {
		return Message{}, err
	}
	if m.Status == "" {
		m.Status = StatusComplete
	}
	var code, mdl *string
	if m.ErrorCode != "" {
		code = &m.ErrorCode
	}
	if m.Model != "" {
		mdl = &m.Model
	}
	return scanMessage(tx.QueryRow(ctx, `INSERT INTO chat_messages
			(owner_id, household_id, session_id, seq, role, content, tool_calls, citations, proposals, status, error_code, model)
		VALUES ($1, $2, $3, (SELECT COALESCE(max(seq), 0) + 1 FROM chat_messages WHERE session_id = $3),
			$4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING `+messageColumns,
		sc.UserID, sc.HouseholdID, m.SessionID, string(m.Role), m.Content, calls, cites, props, string(m.Status), code, mdl))
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// listMessages returns a session's messages with seq > after, oldest first; with last > 0 only the
// last that many of them.
func listMessages(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, after int64, last int) ([]Message, error) {
	q := `SELECT ` + messageColumns + ` FROM chat_messages WHERE session_id = $1 AND seq > $2 ORDER BY seq`
	args := []any{sessionID, after}
	if last > 0 {
		q = `SELECT ` + messageColumns + ` FROM chat_messages WHERE session_id = $1 AND seq > $2 ORDER BY seq DESC LIMIT $3`
		args = append(args, last)
	}
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if last > 0 {
		slices.Reverse(out)
	}
	return out, rows.Err()
}

func countMessages(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, after int64) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE session_id = $1 AND seq > $2`, sessionID, after).Scan(&n)
	return n, err
}

func deleteMessage(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM chat_messages WHERE id = $1`, id)
	return err
}

// proposalState is a proposed action as proposed_actions has it now.
type proposalState struct {
	Kind   string
	Params []byte
	Status actions.Status
}

// proposalStates reads the current state of proposals visible in tx.
func proposalStates(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]proposalState, error) {
	out := map[uuid.UUID]proposalState{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, action_kind, params, status FROM proposed_actions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var st proposalState
		var status string
		if err := rows.Scan(&id, &st.Kind, &st.Params, &status); err != nil {
			return nil, err
		}
		st.Status = actions.Status(status)
		out[id] = st
	}
	return out, rows.Err()
}

// prefs are the caller's settings a turn needs.
type prefs struct {
	Locale string
	// FallbackPrivate: the person allowed the second LLM processor to see private content (§9.3).
	FallbackPrivate bool
	// Household is what the prompt's household sentence says (prompt.go).
	Household household
	// loginsWithoutPerson are the household's logins without a person yet (counted as adults).
	loginsWithoutPerson int
}

// userPrefs reads the caller's settings and their household's people and country. The persons are
// identity's (household_persons, ADR 0008 §1), read in the caller's scope; a login without a person yet
// (made by an older release after a rollback, filled at the next start) counts as an adult.
func userPrefs(ctx context.Context, tx pgx.Tx) (prefs, error) {
	var p prefs
	err := tx.QueryRow(ctx, `SELECT u.locale, u.llm_fallback_private, COALESCE(h.country, ''),
			(SELECT count(*) FROM household_persons x WHERE x.household_id = u.household_id AND x.kind = 'adult'),
			(SELECT count(*) FROM users m WHERE m.household_id = u.household_id
					AND NOT EXISTS (SELECT 1 FROM household_persons x WHERE x.user_id = m.id)),
			(SELECT count(*) FROM household_persons x WHERE x.household_id = u.household_id AND x.kind = 'child')
		FROM users u JOIN households h ON h.id = u.household_id WHERE u.id = lh_user_id()`).
		Scan(&p.Locale, &p.FallbackPrivate, &p.Household.Country, &p.Household.Adults, &p.loginsWithoutPerson,
			&p.Household.Children)
	if errors.Is(err, pgx.ErrNoRows) {
		return prefs{Locale: "en"}, nil
	}
	p.Household.Adults += p.loginsWithoutPerson
	return p, err
}

// householdPeople counts the household's adults and children from identity's published port
// (identport.Persons, ADR 0008 §1) when the service has it: the persons the caller sees, plus the
// logins without a person yet. Without the port, or when it fails (logged), the counts userPrefs
// read stay.
func (s *Service) householdPeople(ctx context.Context, sc scope.Scope, p *prefs) {
	if s.persons == nil {
		return
	}
	people, err := s.persons.People(ctx, sc)
	if err != nil {
		s.logger.WarnContext(ctx, "agent: reading the household's persons failed; the prompt counts them itself", "error", err)
		return
	}
	p.Household.Adults = people.Adults() + p.loginsWithoutPerson
	p.Household.Children = people.Children()
}
