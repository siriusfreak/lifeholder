package finance

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Names for nameless bookings (card payments and direct debits often arrive without a
// counterparty). counterparty stays the bank's raw text; display_name is what the UI, search and
// categorisation use. The derivation, best first:
//
//  1. the name other bookings to the same IBAN carry (in the caller's scope; for a booking the
//     household sees, only names the household sees too: a private account's payee never names a
//     shared booking),
//  2. the creditor/debtor (or ultimate creditor/debtor) name of the Enable Banking payload,
//  3. the bank's transaction code text («Kartenzahlung», «Lastschrift») plus the masked IBAN «…1234».

// NameSource says where a display name came from.
type NameSource string

// Name sources.
const (
	NameCounterparty NameSource = "counterparty"
	NameIBAN         NameSource = "iban"
	NameParty        NameSource = "party"
	NameCode         NameSource = "code"
)

// isRealName reports whether a name from src names a party (as opposed to a code text): only real
// names feed merchant normalisation and categorisation.
func (src NameSource) isRealName() bool {
	return src == NameCounterparty || src == NameIBAN || src == NameParty
}

// nameInput is what the derivation looks at.
type nameInput struct {
	Counterparty string
	IBAN         string
	Purpose      string
	Amount       decimal.Decimal
	Raw          []byte
}

// maskedIBAN is «…1234», or "" for nothing IBAN-like.
func maskedIBAN(iban string) string {
	iban = NormalizeIBAN(iban)
	if len(iban) < 8 {
		return ""
	}
	return "…" + iban[len(iban)-4:]
}

// rawNames reads the party name and the transaction code text from a stored bank payload. On a
// debit the other side is the creditor, on a credit the debtor; the ultimate party stands in when
// the direct one has no name.
func rawNames(raw []byte, debit bool) (party, code string) {
	if len(raw) == 0 {
		return "", ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return "", ""
	}
	name := func(key string) string {
		v, ok := m[key]
		if !ok {
			return ""
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			return clean(s)
		}
		var o struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(v, &o) == nil {
			return clean(o.Name)
		}
		return ""
	}
	keys := []string{"debtor", "ultimate_debtor", "debtor_name"}
	if debit {
		keys = []string{"creditor", "ultimate_creditor", "creditor_name"}
	}
	for _, k := range keys {
		if party = name(k); party != "" {
			break
		}
	}
	if v, ok := m["bank_transaction_code"]; ok {
		var c struct {
			Description string `json:"description"`
		}
		if json.Unmarshal(v, &c) == nil {
			code = clean(c.Description)
		}
	}
	return party, code
}

// deriveName names one booking; byIBAN maps a normalised IBAN to the name other bookings carry.
// An empty name means nothing usable was found.
func deriveName(in nameInput, byIBAN map[string]string) (string, NameSource) {
	if c := strings.TrimSpace(in.Counterparty); c != "" {
		return truncate(c, 200), NameCounterparty
	}
	iban := NormalizeIBAN(in.IBAN)
	if n := byIBAN[iban]; iban != "" && n != "" {
		return truncate(n, 200), NameIBAN
	}
	party, code := rawNames(in.Raw, in.Amount.Sign() < 0)
	if party != "" {
		return truncate(party, 200), NameParty
	}
	if code == "" && len([]rune(in.Purpose)) <= 40 {
		// Enable Banking puts the code text into the purpose when the remittance is empty.
		code = clean(in.Purpose)
	}
	label := strings.TrimSpace(strings.Join(nonEmpty(code, maskedIBAN(iban)), " "))
	if label == "" {
		return "", ""
	}
	return truncate(label, 200), NameCode
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ibanNames returns, per counterparty IBAN, the name most bookings the caller sees give it
// (householdOnly: only household-visible bookings hidden from nobody count, hide.go).
func ibanNames(ctx context.Context, tx pgx.Tx, householdOnly bool) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (counterparty_iban) counterparty_iban, counterparty
		FROM transactions WHERE counterparty_iban IS NOT NULL AND counterparty <> ''
		  AND (NOT $1 OR (visibility = 'household' AND hidden_by IS NULL))
		GROUP BY counterparty_iban, counterparty
		ORDER BY counterparty_iban, count(*) DESC, max(booking_date) DESC, counterparty`, householdOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var iban, name string
		if err := rows.Scan(&iban, &name); err != nil {
			return nil, err
		}
		out[NormalizeIBAN(iban)] = name
	}
	return out, rows.Err()
}

// refreshNames (re)derives the display names of the caller's own bookings, idempotently: named
// rows mirror their counterparty, nameless ones get the best derived name. A booking whose name
// changed publishes finance.transaction_renamed (search re-indexes it, the UI refreshes); one that
// gained a real name also gets its merchant re-derived. It returns how many rows changed.
func refreshNames(ctx context.Context, tx pgx.Tx, pub events.Publisher, sc scope.Scope) (int, error) {
	if _, err := tx.Exec(ctx, `UPDATE transactions SET display_name = left(counterparty, 200), display_name_source = 'counterparty'
		WHERE owner_id = lh_user_id() AND counterparty <> ''
		  AND (display_name <> left(counterparty, 200) OR display_name_source IS DISTINCT FROM 'counterparty')`); err != nil {
		return 0, err
	}
	byIBAN, err := ibanNames(ctx, tx, false)
	if err != nil {
		return 0, err
	}
	sharedByIBAN, err := ibanNames(ctx, tx, true)
	if err != nil {
		return 0, err
	}
	// A hidden booking is named as a private one, also when hidden from some members only (hide.go).
	rows, err := tx.Query(ctx, `SELECT id, CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END,
		COALESCE(counterparty_iban, ''), purpose, amount::text, raw,
		display_name, COALESCE(display_name_source, ''), merchant_key
		FROM transactions WHERE owner_id = lh_user_id() AND counterparty = ''`)
	if err != nil {
		return 0, err
	}
	type change struct {
		id      uuid.UUID
		vis     scope.Visibility
		name    string
		src     NameSource
		merch   *Merchant
		oldName string
	}
	var changes []change
	for rows.Next() {
		var id uuid.UUID
		var vis, iban, purpose, amount, name, src, merchantKey string
		var raw []byte
		if err := rows.Scan(&id, &vis, &iban, &purpose, &amount, &raw, &name, &src, &merchantKey); err != nil {
			rows.Close()
			return 0, err
		}
		amt, err := parseDecimal(amount)
		if err != nil {
			rows.Close()
			return 0, err
		}
		names := byIBAN
		if scope.Visibility(vis) == scope.Household {
			names = sharedByIBAN
		}
		n, s := deriveName(nameInput{IBAN: iban, Purpose: purpose, Amount: amt, Raw: raw}, names)
		if n == name && string(s) == src {
			continue
		}
		c := change{id: id, vis: scope.Visibility(vis), name: n, src: s, oldName: name}
		if s.isRealName() {
			if m, ok := normalizeMerchant(n, purpose); ok && m.Key != merchantKey {
				c.merch = &m
			}
		} else if NameSource(src).isRealName() {
			// The name it had is no longer usable (e.g. it came from a booking the household does
			// not see): the merchant derived from it goes too.
			m, _ := normalizeMerchant("", purpose)
			if m.Key != merchantKey {
				c.merch = &m
			}
		}
		changes = append(changes, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range changes {
		var src any
		if c.src != "" {
			src = string(c.src)
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET display_name = $2, display_name_source = $3 WHERE id = $1`,
			c.id, c.name, src); err != nil {
			return 0, err
		}
		if c.merch != nil {
			if err := setMerchant(ctx, tx, c.id, *c.merch); err != nil {
				return 0, err
			}
		}
		if err := pub.Publish(ctx, tx, events.Event{Kind: KindTxRenamed, SubjectKind: SubjectTransaction, SubjectID: c.id,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: c.vis, Origin: "system"}); err != nil {
			return 0, err
		}
	}
	return len(changes), nil
}
