package mail

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PurchaseReader implements port.PurchaseMail for the shipments module (orders, returns,
// warranties, roadmap #14): the caller's own order extractions and a deterministic scan of the
// caller's own mailbox for return and refund mails. Only the mailbox owner's rows are read
// (owner_id = lh_user_id() on top of RLS): a shared order never lets the spouse read the mail.
type PurchaseReader struct {
	db  DB
	loc *time.Location
}

var _ port.PurchaseMail = PurchaseReader{}

// NewPurchaseReader builds the reader; loc is the household's zone (the day an email arrived).
func NewPurchaseReader(db DB, loc *time.Location) PurchaseReader {
	if loc == nil {
		loc = time.UTC
	}
	return PurchaseReader{db: db, loc: loc}
}

// guaranteeScanBody bounds how much of an order mail the Garantie scan reads.
const guaranteeScanBody = 20_000

// Orders implements port.PurchaseMail: the caller's order extractions with an order number, from
// since on (zero = all), oldest first.
func (r PurchaseReader) Orders(ctx context.Context, s scope.Scope, since time.Time) ([]port.MailOrder, error) {
	var from any
	if !since.IsZero() {
		from = since
	}
	var out []port.MailOrder
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT x.id, e.id, x.merchant, x.order_ref, x.total::text, COALESCE(x.currency, 'EUR'),
				x.occurred_on, x.items, COALESCE(e.internal_at, x.created_at),
				(SELECT a.document_id FROM email_attachments a WHERE a.email_id = e.id AND a.document_id IS NOT NULL
					ORDER BY a.part_index LIMIT 1),
				CASE WHEN e.body_text ~* '(garantie|warranty|guarantee)' THEN left(e.body_text, $2) END
			FROM mail_extractions x LEFT JOIN emails e ON e.id = x.email_id AND e.owner_id = lh_user_id()
			WHERE x.kind = 'order' AND x.order_ref <> '' AND x.owner_id = lh_user_id()
			  AND ($1::timestamptz IS NULL OR COALESCE(e.internal_at, x.created_at) >= $1)
			ORDER BY COALESCE(e.internal_at, x.created_at), x.id`, from, guaranteeScanBody)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o port.MailOrder
			var emailID, docID *uuid.UUID
			var total, body *string
			var occurred *time.Time
			var items []byte
			var at time.Time
			if err := rows.Scan(&o.ExtractionID, &emailID, &o.Merchant, &o.OrderRef, &total, &o.Currency, &occurred,
				&items, &at, &docID, &body); err != nil {
				return err
			}
			if emailID != nil {
				o.EmailID = *emailID
			}
			if total != nil {
				if d, err := decimal.NewFromString(*total); err == nil {
					d = d.Abs()
					o.Total = &d
				}
			}
			if occurred != nil {
				o.OrderedOn = *occurred
			} else {
				local := at.In(r.loc)
				o.OrderedOn = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
			}
			o.Items = payableItems(items)
			o.DocumentID = docID
			if body != nil {
				o.GuaranteeMonths = FindGuaranteeMonths(*body)
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, err
}

// maxReturnScan bounds the emails one return scan reads.
const maxReturnScan = 5000

// returnScanBody is how much of a body the return scan looks at.
const returnScanBody = 6000

// returnWords is the cheap SQL pre-filter on the subject; ReadReturnSignal decides.
const returnWords = `(r(ü|ue)cksend|retoure|erstatt|refund|return|gutschrift|r(ü|ue)ckgabe|r(ü|ue)ckzahlung)`

// returnSenders are shop mailboxes that only send return and refund mail.
const returnSenders = `^(rueckgabe|returns?|retouren?|refunds?|ruecksendung)@`

// ReturnSignals implements port.PurchaseMail.
func (r PurchaseReader) ReturnSignals(ctx context.Context, s scope.Scope, f port.ReturnFilter) ([]port.ReturnSignal, error) {
	var since any
	if !f.Since.IsZero() {
		since = f.Since
	}
	var out []port.ReturnSignal
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.from_name, e.from_addr, e.subject, left(e.body_text, $4), e.internal_at,
				COALESCE((SELECT x.merchant FROM mail_extractions x WHERE x.email_id = e.id AND x.merchant <> ''
					ORDER BY x.kind LIMIT 1), '')
			FROM emails e
			WHERE e.owner_id = lh_user_id() AND ($1::timestamptz IS NULL OR e.internal_at >= $1)
			  AND (e.kind IS NULL OR e.kind NOT IN ('newsletter', 'offer', 'discount', 'personal', 'payslip_notice'))
			  AND (e.subject ~* $2 OR e.from_addr ~* $3)
			ORDER BY e.internal_at, e.id LIMIT $5`, since, returnWords, returnSenders, returnScanBody, maxReturnScan)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var fromName, fromAddr, subject, body, merchant string
			var at time.Time
			if err := rows.Scan(&id, &fromName, &fromAddr, &subject, &body, &at, &merchant); err != nil {
				return err
			}
			sig, ok := ReadReturnSignal(subject, body, fromAddr)
			if !ok {
				continue
			}
			sig.EmailID, sig.ReceivedAt = id, at
			sig.SenderDomain = senderDomain(fromAddr)
			switch {
			case merchant != "":
				sig.Merchant = merchant
			case sig.Merchant != "":
			case strings.TrimSpace(fromName) != "":
				sig.Merchant = strings.TrimSpace(fromName)
			default:
				sig.Merchant = sig.SenderDomain
			}
			if carrierSender.MatchString(sig.SenderDomain) {
				// A carrier's mail («Ihre Rücksendung an Otto»): the shop is the one the subject names,
				// never the carrier (its refund would never match); none named = unknown.
				sig.Merchant = ""
				if m := carrierRecipient.FindStringSubmatch(subject); m != nil {
					if name := strings.TrimRight(strings.TrimSpace(m[1]), ". "); !notAShop[strings.ToLower(name)] {
						sig.Merchant = name
					}
				}
			}
			sig.Merchant = truncateRunes(sig.Merchant, 200)
			out = append(out, sig)
		}
		return rows.Err()
	})
	return out, err
}

var (
	returnSender = regexp.MustCompile(returnSenders)
	refundWord   = regexp.MustCompile(`(?i)(refund|erstatt|gutschrift)`)
	// Order matters: «Ihre Rücksendung ist eingegangen» is a received return, not a new one, and a
	// refund mail often also mentions the return.
	refundSubject = regexp.MustCompile(`(?i)(your\s+refund|refund\s+(?:confirmation|issued|on\s+order|for|from|processed)|` +
		`(?:you(?:'ve|\s+have)\s+)(?:received|been\s+issued)\s+a\s+refund|(?:order|item)\s+(?:was|has\s+been)\s+refunded|` +
		`r(?:ü|ue)ckerstattung|erstattung\s+(?:ihrer|deiner|für|fuer|veranlasst|ist|wurde|des|der|von)|` +
		`(?:betrag|geld)\s+(?:wurde\s+)?(?:erstattet|zurückerstattet|zurueckerstattet)|gutschrift\s+(?:für|fuer|zu)\s+(?:ihre|deine)[rn]?\s+` +
		`(?:r(?:ü|ue)cksendung|retoure|bestellung)|r(?:ü|ue)ckzahlung\s+(?:für|fuer|ihrer|deiner|zu))`)
	receivedSubject = regexp.MustCompile(`(?i)((?:r(?:ü|ue)cksendung|retoure|r(?:ü|ue)ckgabe)\s+(?:ist\s+|wurde\s+)?` +
		`(?:bei\s+uns\s+)?(?:eingegangen|erhalten|angekommen|eingetroffen)|(?:we(?:'ve|\s+have)?\s+)received\s+your\s+return|` +
		`return\s+(?:was\s+|has\s+been\s+)?received)`)
	startedSubject = regexp.MustCompile(`(?i)(your\s+return\s+(?:of|drop-?off|label|request|is|has|for)|return\s+(?:label|request|` +
		`started|confirmation|authori[sz]ation)|r(?:ü|ue)cksende(?:etikett|schein|unterlagen|label|code)|` +
		`retouren?(?:label|schein|etikett|code)|r(?:ü|ue)cksendung\s+(?:angemeldet|bestätigt|bestaetigt|registriert|erfasst|` +
		`erstellt|vorbereitet)|(?:ihre|deine)\s+r(?:ü|ue)cksendung|retoure\s+(?:angemeldet|bestätigt|bestaetigt|erstellt)|` +
		`(?:ihre|deine)\s+retoure)`)
	// Not a shop's refund: tax, insurers, health insurance, deposits.
	notPurchaseRefund = regexp.MustCompile(`(?i)(steuer|\btax\b|finanzamt|krankenkasse|versicherung|insurance|kaution|` +
		`pfand|rundfunk|nebenkosten|newsletter)`)
	// The shop a PayPal-style subject names: «Refund confirmation for Decathlon», «Your refund from Apple».
	subjectShop = regexp.MustCompile(`(?i)refund\s+(?:confirmation\s+)?(?:for|from)\s+(?:your\s+)?([\p{L}\p{N}][\p{L}\p{N}&.' -]{1,60})`)
	// The article: «Your return of X....», «Your refund for X....».
	subjectItem = regexp.MustCompile(`(?i)your\s+(?:return\s+of|refund\s+for)\s+(.+)$`)
	// Order numbers: Amazon's 3-7-7 form, else a labelled reference with at least one digit.
	amazonOrder = regexp.MustCompile(`\b(\d{3}-\d{7}-\d{7})\b`)
	labelledRef = regexp.MustCompile(`(?i)(?:bestell(?:ung|nummer|-nr\.?|nr\.?)|auftrags(?:nummer|-nr\.?)|order\s*(?:number|no\.?|nr\.?|#|id)|order)\s*[:#]?\s*#?([A-Z0-9][A-Z0-9-]{4,30})`)
	// An amount with thousands separators («1.234,56», «1,299.00») or without («24,90»).
	refundAmount = regexp.MustCompile(`(?i)(?:refund(?:\s+(?:total|amount))?|erstattungsbetrag|erstattung|erstattet|gutschrift|` +
		`r(?:ü|ue)ckzahlung|betrag|total|summe)\D{0,40}?(?:€|eur)\s?` + amountNumber + `|` +
		`(?:refund(?:\s+(?:total|amount))?|erstattungsbetrag|erstattung|erstattet|gutschrift|r(?:ü|ue)ckzahlung|betrag|total|summe)` +
		`\D{0,40}?` + amountNumber + `\s?(?:€|eur\b)`)
	// Shipping costs next to an amount are not the refund («Summe: 5,00 € Versand»).
	shippingAfter  = regexp.MustCompile(`(?i)^[^\p{L}\p{N}]{0,6}(versand|shipping|porto|liefer|delivery)`)
	shippingBefore = regexp.MustCompile(`(?i)(versand|shipping|porto|liefer|delivery)`)
	// Carriers' mailboxes: a return mail from them names the shop in its subject at best.
	carrierSender    = regexp.MustCompile(`^(dhl|deutschepost|post|dpd|hermesworld|myhermes|hermes-europe|gls-pakete|gls-group|ups|fedex|evri)\.`)
	carrierRecipient = regexp.MustCompile(`(?i)\b(?:an|to|für|fuer|for)\s+([\p{L}\p{N}][\p{L}\p{N}&.' -]{1,40}?)\s*(?:$|[,:(!])`)
)

// notAShop are words a carrier's subject puts where a shop's name could stand.
var notAShop = map[string]bool{"sie": true, "dich": true, "you": true, "uns": true, "ihre": true, "deine": true, "den": true,
	"die": true, "das": true, "den absender": true, "the sender": true, "absender": true, "sender": true, "händler": true,
	"haendler": true, "retailer": true}

// amountNumber captures a money amount with two decimals, thousands separators allowed.
const amountNumber = `(\d{1,3}(?:[.,\x{00a0} ]\d{3})+[.,]\d{2}|\d{1,6}[.,]\d{2})`

// parseMoney reads «1.234,56», «1,299.00», «24,90» or «12.99»: the last separator before two final
// digits is the decimal point, any other is a thousands separator.
func parseMoney(s string) *decimal.Decimal {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return nil
	}
	intPart, frac := s[:len(s)-3], s[len(s)-2:]
	var b strings.Builder
	for _, r := range intPart {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return parseAmount(b.String() + "." + frac)
}

// findRefundAmount is the first refund amount in text that is not a shipping cost.
func findRefundAmount(text string) *decimal.Decimal {
	for _, m := range refundAmount.FindAllStringSubmatchIndex(text, 10) {
		lo, hi := m[2], m[3]
		if lo < 0 {
			lo, hi = m[4], m[5]
		}
		if shippingAfter.MatchString(text[m[1]:min(len(text), m[1]+30)]) || shippingBefore.MatchString(text[m[0]:lo]) {
			continue
		}
		if d := parseMoney(text[lo:hi]); d != nil {
			return d
		}
	}
	return nil
}

// ReadReturnSignal decides whether an email is about a return or a refund (by its subject, or by a
// shop's returns mailbox) and reads the order number, article and refund amount it names.
func ReadReturnSignal(subject, body, fromAddr string) (port.ReturnSignal, bool) {
	subj := strings.TrimSpace(subject)
	kind := ""
	switch {
	case refundSubject.MatchString(subj):
		kind = port.RefundIssued
	case receivedSubject.MatchString(subj):
		kind = port.ReturnReceived
	case startedSubject.MatchString(subj):
		kind = port.ReturnStarted
	case returnSender.MatchString(strings.ToLower(strings.TrimSpace(fromAddr))):
		// A returns mailbox with an unusual subject: a return in progress.
		if refundWord.MatchString(subj) {
			kind = port.RefundIssued
		} else {
			kind = port.ReturnStarted
		}
	}
	if kind == "" || notPurchaseRefund.MatchString(subj) {
		return port.ReturnSignal{}, false
	}
	sig := port.ReturnSignal{Kind: kind, Currency: "EUR"}
	if m := subjectItem.FindStringSubmatch(subj); m != nil {
		sig.Item = truncateRunes(strings.TrimRight(strings.TrimSpace(m[1]), ". …"), 300)
	} else if m := subjectShop.FindStringSubmatch(subj); m != nil {
		sig.Merchant = strings.TrimRight(strings.TrimSpace(m[1]), ". ")
	}
	text := subj + "\n" + body
	if m := amazonOrder.FindStringSubmatch(text); m != nil {
		sig.OrderRef = m[1]
	} else if m := labelledRef.FindStringSubmatch(text); m != nil && strings.ContainsAny(m[1], "0123456789") {
		sig.OrderRef = strings.TrimRight(m[1], "-")
	}
	sig.Amount = findRefundAmount(text)
	return sig, true
}

var (
	// «2 Jahre Herstellergarantie», «3-year warranty», «Garantie: 5 Jahre».
	// «mit 5 Jahren Garantie», «24 Monaten Herstellergarantie» (dative) count too.
	guaranteeBefore = regexp.MustCompile(`(?i)(\d{1,2})\s*-?\s*(jahr(?:en?)?|years?|monat(?:en?)?|months?)\s+(?:(?:volle|full)\s+)?` +
		`(hersteller-?)?(garantie|warranty|guarantee)`)
	guaranteeAfter = regexp.MustCompile(`(?i)(hersteller)?garantie\s*[:：]\s*(\d{1,2})\s*(jahr(?:en?)?|monat(?:en?)?)`)
	// An offer to buy more cover is not the goods' Garantie.
	guaranteeAdvert = regexp.MustCompile(`(?i)(verlänger|verlaenger|extended|protect|schutzbrief|schutzplan|versicherung|insurance|` +
		`zusätzlich|zusaetzlich|optional|jetzt\s|abschließen|abschliessen|zubuchen|kaufen|buy|add\s|care\b|plus\b)`)
)

// FindGuaranteeMonths reads a manufacturer's Garantie stated for the goods; 0 when none (offers to
// buy an extended warranty do not count). Bounded to 6 months … 10 years.
func FindGuaranteeMonths(text string) int {
	months := func(n int, unit string) int {
		if strings.HasPrefix(strings.ToLower(unit), "j") || strings.HasPrefix(strings.ToLower(unit), "y") {
			return n * 12
		}
		return n
	}
	ok := func(loc []int) bool {
		window := text[max(0, loc[0]-80):min(len(text), loc[1]+80)]
		return !guaranteeAdvert.MatchString(window)
	}
	best := 0
	for _, m := range guaranteeBefore.FindAllStringSubmatchIndex(text, 20) {
		n, _ := strconv.Atoi(text[m[2]:m[3]])
		if v := months(n, text[m[4]:m[5]]); v >= 6 && v <= 120 && ok(m) && v > best {
			best = v
		}
	}
	for _, m := range guaranteeAfter.FindAllStringSubmatchIndex(text, 20) {
		n, _ := strconv.Atoi(text[m[4]:m[5]])
		if v := months(n, text[m[6]:m[7]]); v >= 6 && v <= 120 && ok(m) && v > best {
			best = v
		}
	}
	return best
}
