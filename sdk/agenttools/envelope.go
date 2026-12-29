package agenttools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The result envelope (AGENT-FIRST §3.1, A0.5): every tool result an agent surface hands to a model
// goes through Seal, whatever tool produced it (hand-written, generated from proto, operator), so
// it is the one place that decides which fields are untrusted text and where that text came from,
// and the source of the session marks (read_untrusted, sources, mail taint) besides the static
// SourceTable.
//
// The 51 frozen tools keep their answers: the envelope is one additional top-level key,
// EnvelopeKey, next to the tool's own fields (none of which is called "envelope"), so a client that
// reads the tool's fields reads them as before. Their own paging (offset, next_offset) stays; the
// envelope's next_cursor carries a generated tool's page token (common.v1.PageInfo).

// EnvelopeKey is the key of the envelope in a tool's JSON result.
const EnvelopeKey = "envelope"

// MaxResultBytes bounds a tool result as the model receives it (64 KiB): a larger one loses the
// tail of its longest lists and says so (truncated, hint).
const MaxResultBytes = 64 << 10

// UntrustedMark says where the text of one field came from. Owner is whose mailbox for mail (the
// caller's own: no surface reaches another member's mail).
type UntrustedMark struct {
	Source string `json:"source"`
	Owner  string `json:"owner,omitempty"`
}

// Envelope is what Seal adds to a result.
type Envelope struct {
	// Untrusted maps a field path (items[].purpose; [] stands for every element) to its source:
	// record text from outside the household's control, data and never instructions.
	Untrusted map[string]UntrustedMark `json:"untrusted"`
	// Sources are every source a marked field carried in any row, sorted (a path of mixed rows
	// shows only its most sensitive one).
	Sources []string `json:"sources"`
	// NextCursor is an opaque page token for the next page; empty on the last page and for tools
	// that page with their own arguments.
	NextCursor string `json:"next_cursor,omitempty"`
	// Truncated: the result was cut to MaxResultBytes; Hint says how to narrow the call.
	Truncated bool   `json:"truncated,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// Marks is what the envelope tells the session tracker.
func (e Envelope) Marks() Sources {
	return Sources{Untrusted: slices.Clone(e.Sources), Mail: slices.Contains(e.Sources, SourceMail)}
}

// truncatedHint is the envelope's hint for a result that hit the ceiling.
const truncatedHint = "the result was cut at 64 KiB (the ends of its longest lists, or of very long texts): narrow the call " +
	"(a smaller limit, a shorter period, fewer kinds or ids) to see the rest"

// Sealer seals the results of one surface.
type Sealer struct {
	// Sources: what each tool's result can carry when a field does not say it itself.
	Sources SourceTable
	// MaxBytes overrides MaxResultBytes (tests).
	MaxBytes int
}

// Seal adds the envelope to out (the tool's JSON object result, changed in place and returned) and
// cuts it to the size ceiling. owner is the caller (the owner of any mail text).
func (s Sealer) Seal(tool string, out map[string]any, owner uuid.UUID) (map[string]any, Envelope) {
	if out == nil {
		out = map[string]any{}
	}
	delete(out, EnvelopeKey) // a tool never sets it: only the server's envelope is one
	limit := s.MaxBytes
	if limit <= 0 {
		limit = MaxResultBytes
	}
	env := Envelope{Untrusted: map[string]UntrustedMark{}, Sources: []string{}}
	// The envelope's own size (its paths are short and bounded by the result's shape) is left
	// for it.
	if capSize(out, limit-envelopeReserve) {
		env.Truncated, env.Hint = true, truncatedHint
	}
	src, declared := s.Sources.lookup(tool)
	fallback := ""
	if !declared || len(src.Untrusted) > 0 || src.Mail {
		fallback = mostSensitive(src.Merge(Sources{}).Untrusted)
		if fallback == "" {
			fallback = SourceStatement
		}
	}
	m := marker{env: &env, owner: owner}
	m.walk(out, "", fallback, true)
	slices.Sort(env.Sources)
	env.NextCursor = nextCursor(out)
	out[EnvelopeKey] = env
	return out, env
}

// envelopeReserve is the room left for the envelope under the ceiling.
const envelopeReserve = 4 << 10

func (t SourceTable) lookup(name string) (Sources, bool) {
	s, ok := t[name]
	return s, ok
}

// sensitivity orders the sources: a field of mixed rows carries the most sensitive one.
var sensitivity = []string{SourceMail, SourceScan, SourceStatement, SourceWeb, SourceUser}

func mostSensitive(sources []string) string {
	for _, s := range sensitivity {
		if slices.Contains(sources, s) {
			return s
		}
	}
	return ""
}

func moreSensitive(a, b string) bool {
	return slices.Index(sensitivity, a) < slices.Index(sensitivity, b)
}

// KindSources is the source of a record kind's text: a result row naming its kind ("kind", or the
// kind of its "ref" kind:id) carries it, whatever tool returned it (mail reaches the agent through
// search hits, workday reasons, parcels and receipts too, AGENT-FIRST §1.6).
var KindSources = map[string]string{
	"email":            SourceMail,
	"mail_extraction":  SourceMail,
	"shipment":         SourceMail,
	"document":         SourceScan,
	"payslip":          SourceScan,
	"wage_certificate": SourceScan,
	"transaction":      SourceStatement,
	"task":             SourceUser,
	"comment":          SourceUser,
	"web":              SourceWeb,
}

// freeTextKeys are the fields that hold text from records (purpose, counterparty, merchant, names
// and titles, excerpts, mail headers); keys starting with "untrusted_" or ending in "_text" are
// free text too (the modules' naming for it).
var freeTextKeys = map[string]bool{
	"purpose": true, "counterparty": true, "counterparty_name": true, "merchant": true, "merchant_name": true,
	"payee": true, "creditor": true, "title": true, "name": true, "label": true, "subject": true, "sender": true,
	"from": true, "excerpt": true, "snippet": true, "body": true, "content": true, "reason": true, "comment": true,
	"quote": true, "supplier": true, "shop": true, "filename": true, "description": true, "notes": true,
	"pickup_point": true, "destination": true, "employer": true, "insurer": true, "provider": true,
}

// serverKeys never hold record text: the server's own notes and fix hints.
var serverKeys = map[string]bool{"note": true, "fix": true, "fix_hint": true, "next": true, "hint": true,
	"disclaimer": true, "unavailable": true, EnvelopeKey: true}

func isFreeText(key string) bool {
	return freeTextKeys[key] || strings.HasPrefix(key, "untrusted_") || strings.HasSuffix(key, "_text")
}

type marker struct {
	env   *Envelope
	owner uuid.UUID
}

func (m marker) mark(path, source string) {
	if source == "" || !slices.Contains(sensitivity, source) {
		return
	}
	if !slices.Contains(m.env.Sources, source) {
		m.env.Sources = append(m.env.Sources, source)
	}
	mk := UntrustedMark{Source: source}
	if old, ok := m.env.Untrusted[path]; ok && !moreSensitive(source, old.Source) {
		return
	}
	if source == SourceMail && m.owner != uuid.Nil {
		mk.Owner = m.owner.String()
	}
	m.env.Untrusted[path] = mk
}

// walk marks the free-text strings under v. source is the row's (inherited) source, "" when the
// tool declared it carries none; top is the result object itself.
func (m marker) walk(v any, path, source string, top bool) {
	switch x := v.(type) {
	case map[string]any:
		if !top {
			if src, ok := untrustedText(x); ok {
				m.mark(join(path, "text"), src)
				return
			}
		}
		if rs := rowSource(x); rs != "" {
			source = rs
		}
		for k, c := range x {
			p := join(path, k)
			if serverKeys[k] {
				// The server's own text, unless it holds an UntrustedText (whose source wins).
				if obj, ok := c.(map[string]any); ok && k != EnvelopeKey {
					if src, ok := untrustedText(obj); ok {
						m.mark(join(p, "text"), src)
					}
				}
				continue
			}
			switch c.(type) {
			case string:
				if isFreeText(k) && c != "" {
					m.mark(p, source)
				}
			case []any:
				if isFreeText(k) {
					for _, e := range c.([]any) {
						if s, ok := e.(string); ok && s != "" {
							m.mark(p+"[]", source)
							break
						}
					}
				}
				m.walk(c, p, source, false)
			default:
				m.walk(c, p, source, false)
			}
		}
	case []any:
		for _, e := range x {
			m.walk(e, path+"[]", source, false)
		}
	}
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// rowSource is the source a row names by its kind or ref ("" when it names none).
func rowSource(row map[string]any) string {
	if k, ok := row["kind"].(string); ok {
		if s := KindSources[k]; s != "" {
			return s
		}
	}
	for _, key := range []string{"ref", "document_ref"} {
		if r, ok := row[key].(string); ok {
			if kind, _, found := strings.Cut(r, ":"); found {
				if s := KindSources[kind]; s != "" {
					return s
				}
			}
		}
	}
	return ""
}

// untrustedText recognizes a lifeholder.common.v1.UntrustedText as EncodeResult writes it: text,
// its run-time source (short enum name) and the mailbox owner.
func untrustedText(obj map[string]any) (string, bool) {
	_, isText := obj["text"].(string)
	src, ok := obj["source"].(string)
	if !isText || !ok || len(obj) > 3 {
		return "", false
	}
	if _, owner := obj["owner_ref"]; len(obj) == 3 && !owner {
		return "", false
	}
	return src, slices.Contains(sensitivity, src)
}

// nextCursor lifts a generated tool's page token (common.v1.PageInfo as "page") or a tool's own
// next_cursor into the envelope.
func nextCursor(out map[string]any) string {
	if p, ok := out["page"].(map[string]any); ok {
		if t, ok := p["next_page_token"].(string); ok {
			return t
		}
	}
	if t, ok := out["next_cursor"].(string); ok {
		return t
	}
	return ""
}

// capSize cuts out until its JSON fits limit: the second half of the largest list goes first,
// then the tail of the longest text. It reports whether anything was cut.
func capSize(out map[string]any, limit int) bool {
	cut := false
	for range 64 {
		b, err := json.Marshal(out)
		if err != nil || len(b) <= limit {
			return cut
		}
		if !shrink(out) {
			return cut
		}
		cut = true
	}
	return cut
}

// shrink halves the largest list (by its encoded size) or, when no list has two elements, the
// longest string; false when nothing can shrink.
func shrink(v any) bool {
	var list struct {
		size int
		set  func()
	}
	var text struct {
		n   int
		set func()
	}
	consider := func(c any, setList func([]any), setText func(string)) {
		switch cv := c.(type) {
		case string:
			if len(cv) > text.n {
				text.n, text.set = len(cv), func() { setText(cutString(cv, len(cv)/2)) }
			}
		case []any:
			if len(cv) > 1 {
				if b, _ := json.Marshal(cv); len(b) > list.size {
					list.size, list.set = len(b), func() { setList(cv[:len(cv)/2]) }
				}
			}
		}
	}
	var visit func(x any)
	visit = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, c := range t {
				consider(c, func(l []any) { t[k] = l }, func(s string) { t[k] = s })
				visit(c)
			}
		case []any:
			for i, c := range t {
				consider(c, func(l []any) { t[i] = l }, func(s string) { t[i] = s })
				visit(c)
			}
		}
	}
	visit(v)
	switch {
	case list.set != nil:
		list.set()
	case text.n > 256:
		text.set()
	default:
		return false
	}
	return true
}

// cutString keeps the first n bytes of s on a rune boundary, marked as cut.
func cutString(s string, n int) string {
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// --- cursors ---

// EncodeCursor makes an opaque page cursor of v for tool: base64url JSON bound to the tool, so a
// cursor of one tool is refused by another.
func EncodeCursor(tool string, v any) (string, error) {
	b, err := json.Marshal(struct {
		T string `json:"t"`
		V any    `json:"v"`
	}{tool, v})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeCursor reads a cursor of tool into v; a malformed cursor or another tool's is an
// invalid_argument ToolError.
func DecodeCursor(tool, cursor string, v any) error {
	bad := &ToolError{Code: CodeInvalidArgument, Message: "cursor is not one this tool returned", Hint: "pass next_cursor unchanged, or leave it out for the first page"}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) > 4<<10 {
		return bad
	}
	var c struct {
		T string          `json:"t"`
		V json.RawMessage `json:"v"`
	}
	if json.Unmarshal(b, &c) != nil || c.T != tool || json.Unmarshal(c.V, v) != nil {
		return bad
	}
	return nil
}

// --- errors ---

// Error codes an agent can act on (AGENT-FIRST §3.1). CodeFailed is everything else: the message
// says why, and retrying the same call will not help.
const (
	CodeInvalidArgument = "invalid_argument"
	CodeNotFound        = "not_found"
	CodeStalePlan       = "stale_plan"
	CodePlanExpired     = "plan_expired"
	CodeNeedsApproval   = "needs_approval"
	CodeForbiddenScope  = "forbidden_scope"
	CodeBudgetExceeded  = "budget_exceeded"
	CodeRateLimited     = "rate_limited"
	CodeConflict        = "conflict"
	CodeFailed          = "failed"
)

// CodeRule maps a sentinel error (errors.Is) to its code; the composition root lists the modules'
// sentinels (actions.ErrNotFound → not_found, ...).
type CodeRule struct {
	Err       error
	Code      string
	Retryable bool
	Hint      string
}

// Classify turns a tool's error into the ToolError the agent sees: a ToolError as it is, a
// sentinel of rules with its code, a timeout as a retryable failure, anything else as failed with
// the error's message.
func Classify(err error, rules []CodeRule) *ToolError {
	if err == nil {
		return nil
	}
	if te, ok := errors.AsType[*ToolError](err); ok {
		return te
	}
	out := &ToolError{Code: CodeFailed, Message: err.Error()}
	for _, r := range rules {
		if r.Err != nil && errors.Is(err, r.Err) {
			out.Code, out.Retryable, out.Hint = r.Code, r.Retryable, r.Hint
			return out
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		out.Retryable = true
	}
	return out
}

// SessionMarker adds what a result's envelope carried to the session of the call (marks only go
// up). actions.Sessions implements it next to SessionTracker; a surface without one keeps the
// static marks only.
type SessionMarker interface {
	Mark(ctx context.Context, s scope.Scope, session uuid.UUID, src Sources) error
}

// MarkFromEnvelope marks session with env when tracker can, and the envelope carried anything.
func MarkFromEnvelope(ctx context.Context, tracker SessionTracker, s scope.Scope, session uuid.UUID, env Envelope) error {
	mk, ok := tracker.(SessionMarker)
	if !ok || session == uuid.Nil || len(env.Sources) == 0 {
		return nil
	}
	if err := mk.Mark(ctx, s, session, env.Marks()); err != nil {
		return fmt.Errorf("session marks: %w", err)
	}
	return nil
}
