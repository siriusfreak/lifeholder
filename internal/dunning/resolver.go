package dunning

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver turns letter ids into links for the viewer, so a case («Дела», §9.44) can hold a
// Mahnung. Letters are private to their owner (RLS), so another member's id resolves to nothing;
// the title names the sender, the stage and the letter day, never mail text.
type Resolver struct{}

var _ prefs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectLetter }

var stageTitle = map[string]string{"reminder": "Zahlungserinnerung", "mahnung": "Mahnung", "inkasso": "Inkasso",
	"lawyer": "Anwaltsschreiben", "court_order": "Mahnbescheid", "enforcement_order": "Vollstreckungsbescheid"}

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]prefs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, stage, title, creditor, collector, letter_date FROM dunning_letters
		WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []prefs.Ref
	for rows.Next() {
		var r prefs.Ref
		var stage, title, creditor, collector string
		var day *time.Time
		if err := rows.Scan(&r.ID, &stage, &title, &creditor, &collector, &day); err != nil {
			return nil, err
		}
		parts := []string{stageTitle[stage]}
		if parts[0] == "" {
			parts[0] = "Mahnung"
		}
		switch {
		case collector != "" && creditor != "":
			parts = append(parts, collector+" ("+creditor+")")
		case collector != "":
			parts = append(parts, collector)
		case creditor != "":
			parts = append(parts, creditor)
		case title != "":
			parts = append(parts, title)
		}
		if day != nil {
			parts = append(parts, "· "+day.Format(time.DateOnly))
		}
		r.Kind, r.Visibility, r.URL = SubjectLetter, scope.Private, "/dunning"
		r.Title = strings.Join(parts, " ")
		out = append(out, r)
	}
	return out, rows.Err()
}
