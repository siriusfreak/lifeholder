package finance

import (
	"context"
	"math/big"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SEPA direct-debit references in a booking's purpose. Enable Banking has no fields for the
// creditor identifier and the mandate: German banks put them into the remittance text, as the
// structured SEPA keys («CRED+DE98ZZZ09999999999 MREF+M-123») or spelled out
// («Gläubiger-ID: DE98ZZZ09999999999, Mandatsreferenz: M-123»).
var (
	credKeyRe = regexp.MustCompile(`(?i)(?:\bCRED\+|gl(?:ä|ae|a)ubiger[- ]?(?:id|identifikationsnummer)\b[:.]?|` +
		`\bcreditor[- ]?id(?:entifier)?\b[:.]?|\bCI\b[:.])\s*([A-Z]{2}[0-9]{2}[A-Z0-9]{3}[A-Z0-9]{1,28})\b`)
	// A bare creditor id with the usual «ZZZ» business code, anywhere in the text.
	credBareRe = regexp.MustCompile(`\b([A-Z]{2}[0-9]{2}ZZZ[A-Z0-9]{5,28})\b`)
	mrefKeyRe  = regexp.MustCompile(`(?i)(?:\bMREF\+|\bmandats?(?:referenz|ref\.?|-?ref)\b[:.]?|\bmandate\s+(?:reference|ref\.?|id)\b[:.]?)\s*` +
		`([A-Za-z0-9+?/:().,'-]{1,35})`)
	// The next structured key ends a value glued to it («MREF+M-123CRED+…» never happens, but
	// «MREF+M-123 CRED+…» does once lines are joined).
	sepaKeyRe = regexp.MustCompile(`(?:EREF|KREF|MREF|CRED|SVWZ|ABWA|ABWE|IBAN|BIC|DEBT)\+`)
)

// SEPARefs reads the creditor identifier and the mandate reference from a booking's purpose; ""
// for what it does not contain. A creditor id must pass its ISO 7064 check digits.
func SEPARefs(purpose string) (creditorID, mandate string) {
	for _, m := range credKeyRe.FindAllStringSubmatch(purpose, -1) {
		if c := strings.ToUpper(m[1]); validCreditorID(c) {
			creditorID = c
			break
		}
	}
	if creditorID == "" {
		for _, m := range credBareRe.FindAllStringSubmatch(purpose, -1) {
			if validCreditorID(m[1]) {
				creditorID = m[1]
				break
			}
		}
	}
	if m := mrefKeyRe.FindStringSubmatch(purpose); m != nil {
		v := m[1]
		if loc := sepaKeyRe.FindStringIndex(v); loc != nil {
			v = v[:loc[0]]
		}
		v = strings.TrimRight(v, ".,:;")
		if v != "" && !strings.EqualFold(v, "NOTPROVIDED") && v != creditorID {
			mandate = v
		}
	}
	return creditorID, mandate
}

// validCreditorID checks a SEPA creditor identifier: country, two check digits, a three-character
// business code (not part of the check) and the national id; the check digits are ISO 7064
// MOD 97-10 over national id + country + "00", letters as numbers (A = 10).
func validCreditorID(id string) bool {
	if len(id) < 8 || len(id) > 35 {
		return false
	}
	rearranged := id[7:] + id[:2] + id[2:4]
	var sb strings.Builder
	for _, r := range rearranged {
		switch {
		case r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			sb.WriteString(big.NewInt(int64(r - 'A' + 10)).String())
		default:
			return false
		}
	}
	n, ok := new(big.Int).SetString(sb.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

// withSEPARefs fills a raw booking's creditor id and mandate from its purpose when the source had
// no fields for them.
func withSEPARefs(t RawTransaction) RawTransaction {
	if t.CreditorID != "" && t.MandateRef != "" {
		return t
	}
	c, m := SEPARefs(t.Purpose)
	if t.CreditorID == "" {
		t.CreditorID = c
	}
	if t.MandateRef == "" {
		t.MandateRef = m
	}
	return t
}

// fillSEPARefs is the upkeep backfill: the caller's own bookings without a creditor id or mandate
// whose purpose names one get it. Idempotent; returns how many rows changed.
func fillSEPARefs(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id, purpose, COALESCE(creditor_id, ''), COALESCE(mandate_ref, '') FROM transactions
		WHERE owner_id = lh_user_id() AND (creditor_id IS NULL OR mandate_ref IS NULL)
		  AND purpose ~* '(CRED\+|MREF\+|gl(ä|ae|a)ubiger|creditor|mandat|[A-Z]{2}[0-9]{2}ZZZ)'`)
	if err != nil {
		return 0, err
	}
	type fill struct {
		id               uuid.UUID
		creditor, mandat string
	}
	var fills []fill
	for rows.Next() {
		var id uuid.UUID
		var purpose, cred, mref string
		if err := rows.Scan(&id, &purpose, &cred, &mref); err != nil {
			rows.Close()
			return 0, err
		}
		c, m := SEPARefs(purpose)
		f := fill{id: id}
		if cred == "" && c != "" {
			f.creditor = c
		}
		if mref == "" && m != "" {
			f.mandat = m
		}
		if f.creditor != "" || f.mandat != "" {
			fills = append(fills, f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range fills {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET creditor_id = COALESCE(creditor_id, $2),
				mandate_ref = COALESCE(mandate_ref, $3) WHERE id = $1`,
			f.id, nullable(truncate(f.creditor, 40)), nullable(truncate(f.mandat, 40))); err != nil {
			return 0, err
		}
	}
	return len(fills), nil
}
