package invest

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EquatePlus PDFs (release confirmation of a vest, sale confirmation, transaction statement) go
// through the broker PDF pipeline like any broker's: stored as a document, read by the LLM
// Extractor into the equateplus plugin's schema (invest.PlanExtraction, task equateplus_pdf.v1),
// every value checked again by the plugin (ReadExtraction), then the same rows as the CSV export
// (EquatePlusBatch). Their source ids carry the document («vest:pdf:<document>:<n>»), and a vest or
// sale the CSV already booked is recognised by its day, kind, quantity and EUR amount
// (enrichFromDocument), so either order of the two imports books each event once.

// accountISIN is the one security an account holds events of ("" when none or several).
func accountISIN(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) (string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT i.isin FROM broker_events e JOIN instruments i ON i.id = e.instrument_id
		WHERE e.account_id = $1 LIMIT 2`, accountID)
	if err != nil {
		return "", err
	}
	isins, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if len(isins) != 1 {
		return "", nil
	}
	return isins[0], nil
}
