package shipments

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Order → delivery → return/refund → warranty (roadmap #14, G5 + F6; ARCHITECTURE.md §9.21).
//
// An order (orders) is the purchase: imported from the caller's mail order extractions
// (mail/port.PurchaseMail) or created with a parcel. Its delivery day is the earliest delivery of
// its parcels, else the day the owner set, else (estimated) the order day — the earlier day, so the
// deadlines shown are never later than the real ones. From it:
//   - Widerruf (§§355, 356 Abs. 2 Nr. 1 BGB): 14 days from receipt of the goods, moved off a weekend
//     or holiday (§193 BGB);
//   - Beweislastumkehr (§477 Abs. 1 BGB, contracts from 2022): a defect that shows within one year
//     is presumed to have existed at delivery;
//   - Gewährleistung (§438 Abs. 1 Nr. 3, Abs. 2 BGB): two years from delivery (§193 BGB applies);
//   - the manufacturer's Garantie, when the mail states one or the owner enters it (§443 BGB).
//
// A return (purchase_returns) starts with a return mail, a parcel the carrier sends back
// (status returned) or the owner; a refund mail announces the money and the run looks for the
// credit on the caller's accounts (bank, PayPal) within 30 days. A return that waited longer than
// the alert period without either opens the private to-do «Возврат денег не пришёл».

// SubjectReturn is how returns appear in events, citations and evidence links.
const SubjectReturn = "purchase_return"

// linkRoleRefund is the evidence_links role of a return's refund credit (purchase_return →
// transaction).
const linkRoleRefund = "refund"

// ReturnStatus is where a return stands.
type ReturnStatus string

const (
	// ReturnAwaiting: the goods went back, no refund yet.
	ReturnAwaiting ReturnStatus = "awaiting"
	// ReturnAnnounced: the shop's mail says it refunded; the credit is not found (yet).
	ReturnAnnounced ReturnStatus = "announced"
	// ReturnRefunded: the credit is found, or the owner said the money came.
	ReturnRefunded ReturnStatus = "refunded"
	// ReturnDismissed: the owner said there is nothing to expect.
	ReturnDismissed ReturnStatus = "dismissed"
)

// Valid reports whether s is a known status.
func (s ReturnStatus) Valid() bool {
	return s == ReturnAwaiting || s == ReturnAnnounced || s == ReturnRefunded || s == ReturnDismissed
}

// Open reports whether money is still expected.
func (s ReturnStatus) Open() bool { return s == ReturnAwaiting || s == ReturnAnnounced }

// DeliverySource says where a purchase's delivery day comes from.
type DeliverySource string

const (
	DeliveryShipment  DeliverySource = "shipment"
	DeliveryManual    DeliverySource = "manual"
	DeliveryEstimated DeliverySource = "estimated" // the order day: no delivery known
	DeliveryUnknown   DeliverySource = "unknown"
)

// Warranty are a purchase's consumer-law dates (all inclusive last days).
type Warranty struct {
	WithdrawalUntil  time.Time
	PresumptionUntil time.Time
	WarrantyUntil    time.Time
	GarantieUntil    *time.Time
}

// WarrantyFrom computes the dates from the delivery day by the law's terms (contractlaw.SaleTerms)
// and the deadline rules of the household's region (ADR 0005), and a manufacturer's Garantie in
// months (0 = none).
func WarrantyFrom(rules region.DeadlineRules, terms contractlaw.SaleTerms, delivered time.Time, garantieMonths int) Warranty {
	d := region.Day(delivered)
	end := func(t region.Term) time.Time {
		return rules.Roll(d, region.AddDuration(d, t.Length, rules.AddMonths), t)
	}
	w := Warranty{
		WithdrawalUntil:  end(terms.Withdrawal),
		PresumptionUntil: rules.AddMonths(d, terms.PresumptionMonths),
		WarrantyUntil:    end(terms.Warranty),
	}
	if garantieMonths > 0 {
		g := rules.AddMonths(d, garantieMonths)
		w.GarantieUntil = &g
	}
	return w
}

// Purchase is one order as the «Гарантии» list shows it.
type Purchase struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Shop       string
	Merchant   string
	OrderRef   string
	Items      []string
	Total      *decimal.Decimal
	Currency   string
	OrderedOn  *time.Time
	// DeliveredOn is the day the warranty dates count from (see Delivery).
	DeliveredOn   *time.Time
	Delivery      DeliverySource
	ShipmentCount int
	Warranty      *Warranty
	// GarantieMonths/GarantieSource: the manufacturer's Garantie («mail» or «manual»).
	GarantieMonths int
	GarantieSource string
	Hidden         bool
	// Owner only: the order mail's extraction (its receipt view in Inbox) and invoice PDF.
	ExtractionID *uuid.UUID
	DocumentID   *uuid.UUID
	// ReturnID/ReturnStatus: the order's return, if any (owner only).
	ReturnID     *uuid.UUID
	ReturnStatus ReturnStatus
}

// Title is the purchase's display name: its first item, else the shop and order number.
func (p Purchase) Title() string {
	if len(p.Items) > 0 && strings.TrimSpace(p.Items[0]) != "" {
		return p.Items[0]
	}
	return p.ShopName() + " " + p.OrderRef
}

// ShopName is the merchant as the mail spells it, else the shop key's brand name.
func (p Purchase) ShopName() string {
	if p.Merchant != "" {
		return p.Merchant
	}
	return ShopDisplayName(p.Shop)
}

// Return is one return of goods and the refund it waits for (always the owner's own).
type Return struct {
	ID                uuid.UUID
	OrderID           *uuid.UUID
	ShipmentID        *uuid.UUID
	Merchant          string
	OrderRef          string
	Item              string
	ExpectedAmount    *decimal.Decimal
	Currency          string
	StartedOn         time.Time
	Source            string
	StartEmailID      *uuid.UUID
	RefundEmailID     *uuid.UUID
	RefundAnnouncedOn *time.Time
	RefundTxID        *uuid.UUID
	RefundAmount      *decimal.Decimal
	RefundedOn        *time.Time
	Status            ReturnStatus
	Manual            bool
	TaskOpen          bool
	TaskSeq           int
	CreatedAt         time.Time
}

// Waiting is how many days the return has waited for its money on day today (0 once refunded).
func (r Return) Waiting(today time.Time) int {
	if !r.Status.Open() {
		return 0
	}
	return max(0, int(region.Day(today).Sub(region.Day(r.StartedOn)).Hours()/24))
}

// Errors of the purchase use cases.
var (
	ErrPurchasesOff = errors.New("shipments: the purchases sources are not connected")
	ErrNotCredit    = errors.New("shipments: not a credit the caller can see")
)

// Default purchase settings.
const (
	// DefaultRefundAlertDays: a return without a refund mail or credit this many days after it
	// started opens the «возврат денег не пришёл» to-do.
	DefaultRefundAlertDays = 21
	// refundWindowDays: the credit is looked for this many days after the return (or the refund
	// mail, when later).
	refundWindowDays = 30
	// alertHorizonDays: older returns never open a to-do (the first run sees a year of mail) and,
	// without one, leave the overview's count; an open to-do stays until the money or a decision.
	alertHorizonDays = 120
	// purchaseHistory: how far back orders are imported (the two years of warranty + a margin).
	purchaseHistory = 3 * 365 * 24 * time.Hour
	// returnHistory: how far back return mail and bookings are read.
	returnHistory = 400 * 24 * time.Hour
)

// nonGoods are merchants whose orders are travel, food or services, not goods with a warranty;
// their orders stay out of the «Гарантии» list unless a parcel came for them.
var nonGoods = []string{"bahn", "booking", "ryanair", "easyjet", "lufthansa", "eurowings", "wizz", "kiwi", "flix",
	"too good to go", "lieferando", "wolt", "uber", "sushi", "pizza", "burger king", "restaurant", "immobilienscout",
	"telekom", "vodafone", "o2", "airbnb", "hotel", "ticket", "eventim", "apotheke", "kino", "spotify", "netflix", "steam",
	"github", "openai", "anthropic", "eventbrite", "lastminute", "check24 energie"}

// nonGoodsWords are matched as whole words only (too short or too common as a substring):
// newspapers.
var nonGoodsWords = []string{"bild", "faz"}

// GoodsLikely reports whether a merchant's orders are probably goods (see nonGoods).
func GoodsLikely(merchant, shop string) bool {
	m := strings.ToLower(merchant + " " + shop)
	for _, w := range nonGoods {
		if strings.Contains(m, w) {
			return false
		}
	}
	for _, w := range strings.FieldsFunc(m, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if slices.Contains(nonGoodsWords, w) {
			return false
		}
	}
	return true
}

// genericWords do not identify a merchant in a booking text.
var genericWords = map[string]bool{"gmbh": true, "shop": true, "online": true, "store": true, "www": true, "com": true,
	"deutschland": true, "germany": true, "europe": true, "ltd": true, "limited": true, "inc": true, "the": true, "und": true,
	"and": true, "sarl": true, "payments": true, "payment": true, "services": true, "marketplace": true, "net": true, "org": true,
	"versand": true, "handel": true, "paypal": true, "klarna": true, "gutschrift": true, "erstattung": true, "refund": true,
	"technology": true, "co": true, "ag": true, "kg": true, "eu": true, "de": true, "official": true, "deutsche": true,
	"berliner": true}

// merchantWords are the distinctive lower-case words of a merchant name («Amazon.de» → amazon).
func merchantWords(names ...string) []string {
	var out []string
	for _, n := range names {
		for _, w := range strings.FieldsFunc(strings.ToLower(n), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if len([]rune(w)) >= 3 && !genericWords[w] && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// alnum keeps letters and digits, upper-cased: order numbers compare without dashes and spaces.
func alnum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// refKey is an order number's comparison key; "" when too short to identify anything.
func refKey(ref string) string {
	k := alnum(ref)
	if len(k) < 5 {
		return ""
	}
	return k
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]{4,}`)

// itemOverlap counts the words (≥ 4 letters) two article texts share.
func itemOverlap(a, b string) int {
	aw := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(a), -1) {
		aw[w] = true
	}
	n := 0
	seen := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(b), -1) {
		if aw[w] && !seen[w] {
			n++
			seen[w] = true
		}
	}
	return n
}

// saleTerms are the statutory terms after a purchase under the caller's household's law, the EU
// minimum without one.
func (s *Service) saleTerms(ctx context.Context, sc scope.Scope) contractlaw.SaleTerms {
	if law, ok := regimes.Of(ctx, s.contracts, sc); ok {
		return law.Sale()
	}
	return contractlaw.EU()
}
