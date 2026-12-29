package server

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wirePayroll builds the payroll module. docs reads a document in the caller's scope:
// documents.Service.Get adapted to payroll.SourceDocument (DocType and Text from the extraction
// JSON's doc_type and full_text; documents.ErrNotFound mapped to payroll.ErrDocumentNotFound).
// tasks is the tasks module's port (Creator, and Closer for the salary to-dos; nil: no to-dos).
// bookings is finance/port.Bookings for the payslip ↔ salary credit matching (nil: off). Its component
// registers Module.EventHandler() with the event dispatcher (document.extracted,
// mail.email_classified, finance.transaction_imported and the account changes),
// gives documents payroll.DocumentDerived as derived rows, and hands Module.Service() to tax as
// payroll/port.Wages.
func wirePayroll(d wireDeps, docs payroll.DocumentReader, tasks tasksport.Creator, bookings finport.Bookings) (*payroll.Module, error) {
	var ex payroll.Extractor
	if e := d.OptionalExtractor(); e != nil {
		ex = e
	}
	return payroll.New(payroll.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Documents: docs,
		Bookings: bookings, Location: d.Loc, Extractor: ex, Tasks: tasks, MailDates: mailDates{db: d.Pools.ScopedOnly()},
		Clock: clockFunc(d.Now), Logger: d.Logger})
}

// mailDates is payroll.MailDates over the mail tables: when the caller's own emails arrived (mail
// is private to its owner, §9.11, so RLS shows only those).
type mailDates struct{ db scopedDB }

var _ payroll.MailDates = mailDates{}

func (m mailDates) EmailDates(ctx context.Context, s scope.Scope, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	if len(ids) == 0 {
		return out, nil
	}
	err := m.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, internal_at FROM emails WHERE id = ANY($1) AND owner_id = lh_user_id()
			AND internal_at IS NOT NULL`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var at time.Time
			if err := rows.Scan(&id, &at); err != nil {
				return err
			}
			out[id] = at
		}
		return rows.Err()
	})
	return out, err
}
