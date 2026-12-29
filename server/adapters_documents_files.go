package server

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/sdk/refs"
)

// payrollDocuments is documents.RecordDocuments for payroll's records: a payslip or a wage
// certificate is read from one document (payslips.document_id, wage_certificates.document_id), so
// get_document_file takes the payslip:<id> refs list_payslips hands out. It reads in the caller's
// scope: a payslip the caller does not see (the spouse's private one) is simply absent, and the
// document is then read under RLS again.
type payrollDocuments struct{}

var _ documents.RecordDocuments = payrollDocuments{}

func (payrollDocuments) Kinds() []string {
	return []string{payroll.SubjectPayslip, payroll.SubjectCertificate}
}

func (payrollDocuments) DocumentsOf(ctx context.Context, tx pgx.Tx, keys []refs.Key) (map[refs.Key]documents.RecordDocument, error) {
	var slips, certs []uuid.UUID
	for _, k := range keys {
		switch k.Kind {
		case payroll.SubjectPayslip:
			slips = append(slips, k.ID)
		case payroll.SubjectCertificate:
			certs = append(certs, k.ID)
		}
	}
	// A payslip's period is the month get_document_file's own_month keeps the pages of.
	rows, err := tx.Query(ctx, `SELECT $3::text, id, document_id, period FROM payslips WHERE id = ANY($1)
		UNION ALL
		SELECT $4::text, id, document_id, NULL::date FROM wage_certificates WHERE id = ANY($2)`,
		slips, certs, payroll.SubjectPayslip, payroll.SubjectCertificate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[refs.Key]documents.RecordDocument{}
	for rows.Next() {
		var k refs.Key
		var rd documents.RecordDocument
		if err := rows.Scan(&k.Kind, &k.ID, &rd.ID, &rd.Month); err != nil {
			return nil, err
		}
		out[k] = rd
	}
	return out, rows.Err()
}
