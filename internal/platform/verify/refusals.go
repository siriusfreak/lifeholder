package verify

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
)

// Refusals is a slog.Handler in front of the command's own. It passes every record on and notes
// the warnings and errors that carry a read-only refusal (SQLSTATE 25006): a module that tries to
// write on a read path, logs the refusal and goes on (a tax source, a cache it could not store)
// returns a result that is not what the server computes, although nothing failed. Run counts the
// section during which such a record was logged as failed (Options.Refusals).
type Refusals struct {
	next slog.Handler
	// pre is a refusal among the attributes of a logger.With.
	pre bool
	log *refusalLog
}

type refusalLog struct {
	mu     sync.Mutex
	byPath map[string][]string
}

// sectionKey carries the JSON Pointer of the section being computed, so a refusal logged with
// the section's context (or one derived from it) is noted for that section.
type sectionKey struct{}

// ownKey marks Run's own log records (a failed section's error), which are no refusal passed over.
type ownKey struct{}

// NewRefusals wraps next.
func NewRefusals(next slog.Handler) *Refusals {
	return &Refusals{next: next, log: &refusalLog{byPath: map[string][]string{}}}
}

// Enabled implements slog.Handler: warnings are always seen, whatever the log level.
func (r *Refusals) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn || r.next.Enabled(ctx, l)
}

// Handle implements slog.Handler.
func (r *Refusals) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Level >= slog.LevelWarn && ctx.Value(ownKey{}) == nil && (r.pre || recordRefused(rec)) {
		path, _ := ctx.Value(sectionKey{}).(string)
		r.log.mu.Lock()
		r.log.byPath[path] = append(r.log.byPath[path], rec.Message)
		r.log.mu.Unlock()
	}
	if !r.next.Enabled(ctx, rec.Level) {
		return nil
	}
	return r.next.Handle(ctx, rec)
}

// WithAttrs implements slog.Handler.
func (r *Refusals) WithAttrs(as []slog.Attr) slog.Handler {
	pre := r.pre || slices.ContainsFunc(as, attrRefused)
	return &Refusals{next: r.next.WithAttrs(as), pre: pre, log: r.log}
}

// WithGroup implements slog.Handler.
func (r *Refusals) WithGroup(name string) slog.Handler {
	return &Refusals{next: r.next.WithGroup(name), pre: r.pre, log: r.log}
}

// take returns and forgets the messages of the refusals noted under path ("" for those logged
// outside every section).
func (r *Refusals) take(path string) []string {
	if r == nil {
		return nil
	}
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	msgs := r.log.byPath[path]
	delete(r.log.byPath, path)
	return msgs
}

// rest returns and forgets every refusal not taken yet, as one message per path.
func (r *Refusals) rest() []string {
	if r == nil {
		return nil
	}
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	var out []string
	for path, msgs := range r.log.byPath {
		out = append(out, refusalText(path, msgs))
	}
	clear(r.log.byPath)
	slices.Sort(out)
	return out
}

func refusalText(path string, msgs []string) string {
	where := "outside the sections"
	if path != "" {
		where = path
	}
	return where + ": " + strings.Join(msgs, "; ")
}

func recordRefused(rec slog.Record) bool {
	if strings.Contains(rec.Message, "SQLSTATE 25006") {
		return true
	}
	refused := false
	rec.Attrs(func(a slog.Attr) bool {
		refused = attrRefused(a)
		return !refused
	})
	return refused
}

func attrRefused(a slog.Attr) bool {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		return slices.ContainsFunc(v.Group(), attrRefused)
	case slog.KindAny:
		if err, ok := v.Any().(error); ok && IsReadOnlyViolation(err) {
			return true
		}
	}
	return strings.Contains(v.String(), "SQLSTATE 25006")
}

// errRefused is a section's error when a read-only refusal was logged and passed over.
func errRefused(msgs []string) error {
	return errors.New("verify: a read path tried to write, logged the refusal (SQLSTATE 25006) and went on: " +
		strings.Join(msgs, "; "))
}
