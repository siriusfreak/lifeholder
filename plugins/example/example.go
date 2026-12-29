// Package example is the example plugin (ADR 0001 §12): what a unit author copies. It imports only
// lifeholder/sdk/** (the archtest rule of plugins/**), so it builds from outside this module as it
// is (the CI job builds it from a module of its own).
//
// It reads a member's notes from a feed (EXAMPLE_FEED_URL, on the one host its manifest's egress
// declares) in a scoped job, keeps them in its own table (its own ledger, migrations/), publishes
// example.note_added, hands its rows to the member's export (an export part), and has one provider
// redirect (the callback route connect, whose state the host checks).
//
// It registers nothing by itself: a build profile links lifeholder/plugins/example/register.
package example

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/export"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// ledger is the plugin's own migrations (ADR 0003).
//
//go:embed migrations/*.sql
var ledger embed.FS

// Versions is the ledger's versions.txt, for the ledger check of its test.
//
//go:embed migrations/versions.txt
var Versions []byte

// EventNoteAdded is published for every new note.
const EventNoteAdded = "example.note_added"

// Def is the plugin's definition; lifeholder/plugins/example/register registers it.
func Def() plugin.Def {
	sub, err := fs.Sub(ledger, "migrations")
	if err != nil {
		panic(err)
	}
	return plugin.Def{Manifest: Manifest, Build: build, Migrations: sub}
}

// build makes the module: the feed's URL is the one required key, so the host never builds the
// plugin without it (activation when_configured).
func build(h plugin.Host) (module.Module, error) {
	feed, err := url.Parse(h.Config().Get("EXAMPLE_FEED_URL"))
	if err != nil || feed.Scheme != "https" || feed.Host == "" {
		return nil, fmt.Errorf("EXAMPLE_FEED_URL %q is not an https URL", h.Config().Get("EXAMPLE_FEED_URL"))
	}
	m := &Module{svc: &Service{db: h.Scoped(), events: h.Events(), http: h.HTTPClient(20 * time.Second), feed: feed,
		now: h.Clock().Now}}
	host.Contribute(h, export.Part{Rank: 9000, Source: exportNotes{svc: m.svc}})
	return m, nil
}

// Module is the plugin's module.
type Module struct {
	module.Base
	svc *Service
}

// Service is what the module does, in the member's scope.
func (m *Module) Service() *Service { return m.svc }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

func (m *Module) EventKinds() []events.KindSpec {
	return []events.KindSpec{{Kind: EventNoteAdded, SubjectKind: "example_note", Description: "a note was added"}}
}

func (m *Module) Jobs(r jobs.Registry) error { return jobs.AddWorker(r, &fetchWorker{svc: m.svc}) }

// CallbackRoutes is the provider redirect GET /api/example/callback/connect: the host checked the
// member's state before it runs, and it records a note.
func (m *Module) CallbackRoutes() []plugin.CallbackRoute {
	return []plugin.CallbackRoute{{Path: "connect", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, err := scope.Require(r.Context())
		if err == nil {
			_, err = m.svc.Add(r.Context(), sc, "connected")
		}
		if err != nil {
			http.Error(w, "the note could not be stored", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})}}
}

// Service reads and writes the notes.
type Service struct {
	db interface {
		InScope(context.Context, scope.Scope, func(pgx.Tx) error) error
	}
	events events.Publisher
	http   *http.Client
	feed   *url.URL
	now    func() time.Time
}

// Note is one note.
type Note struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	Shared    bool
	Title     string
	CreatedAt time.Time
}

// Add stores a note for the member of sc (an existing title is kept) and reports whether it is new.
func (s *Service) Add(ctx context.Context, sc scope.Scope, title string) (bool, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 200 {
		return false, errors.New("example: a note has 1 to 200 characters")
	}
	added := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO example_notes (owner_id, household_id, title) VALUES ($1, $2, $3)
			ON CONFLICT (owner_id, title) DO NOTHING RETURNING id`, sc.UserID, sc.HouseholdID, title).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		added = true
		return s.events.Publish(ctx, tx, events.Event{Kind: EventNoteAdded, SubjectKind: "example_note", SubjectID: id,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: "system"})
	})
	return added, err
}

// List are the notes the member of sc sees, oldest first.
func (s *Service) List(ctx context.Context, sc scope.Scope) ([]Note, error) {
	var out []Note
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility = 'household', title, created_at FROM example_notes
			ORDER BY created_at, title`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n Note
			if err := rows.Scan(&n.ID, &n.OwnerID, &n.Shared, &n.Title, &n.CreatedAt); err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// Fetch reads the member's feed (a JSON list of titles) and stores the new notes; it answers how
// many were new. The feed is dialled through the host's client, which refuses any host but the
// manifest's egress.
func (s *Service) Fetch(ctx context.Context, sc scope.Scope) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.feed.String(), nil)
	if err != nil {
		return 0, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("example: the feed answered %d", resp.StatusCode)
	}
	var titles []string
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&titles); err != nil {
		return 0, fmt.Errorf("example: the feed is not a JSON list of titles: %w", err)
	}
	n := 0
	for _, t := range titles {
		added, err := s.Add(ctx, sc, t)
		if err != nil {
			return n, err
		}
		if added {
			n++
		}
	}
	return n, nil
}

// FetchArgs is the scoped job that fetches one member's feed.
type FetchArgs struct {
	jobs.ScopedArgs
}

func (FetchArgs) Kind() string { return "example.fetch" }

type fetchWorker struct {
	river.WorkerDefaults[FetchArgs]
	svc *Service
}

func (w *fetchWorker) Work(ctx context.Context, j *river.Job[FetchArgs]) error {
	_, err := w.svc.Fetch(ctx, j.Args.Scope())
	return err
}

// exportNotes is the plugin's export part: the notes the member sees, in example/notes.
type exportNotes struct{ svc *Service }

func (exportNotes) Name() string { return "example" }

func (e exportNotes) Export(ctx context.Context, sc scope.Scope, _ export.Query, out export.Sink) error {
	notes, err := e.svc.List(ctx, sc)
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "example/notes", Title: export.L{RU: "Заметки", EN: "Notes", DE: "Notizen"},
		Columns: []export.Column{
			{Key: "title", Type: export.TypeText, Label: export.L{RU: "Заметка", EN: "Note", DE: "Notiz"}},
			{Key: "created_at", Type: export.TypeDateTime, Label: export.L{RU: "Создана", EN: "Created", DE: "Erstellt"}},
		}})
	if err != nil {
		return err
	}
	for _, n := range notes {
		if err := rows.Add(export.Row{OwnerID: n.OwnerID, Shared: n.Shared, Values: []any{n.Title, n.CreatedAt}}); err != nil {
			return err
		}
	}
	return nil
}
