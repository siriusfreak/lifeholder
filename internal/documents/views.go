package documents

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/documents and lifeholder.documents.v1
// serve the same use cases, so this lives here once): how a list request becomes a filter, and
// what a document shows to whom.

// listParams is a document list request as either API reads it, its enums as their strings
// ("" = unset; each API checks its own enums).
type listParams struct {
	Scope, Source, Status, Visibility, DocType, Sort string
	Query, Merchant, Tax                             string
	From, To                                         *time.Time
	// Decimal strings, at most two decimals.
	AmountMin, AmountMax *string
	CurrentOnly          bool
	Cursor               string
	// 0 = the default.
	Limit int
}

var decimalRe = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,2})?$`)

// filter rejects what is out of range with ErrInvalid rather than falling back to defaults.
func (q listParams) filter() (ListFilter, error) {
	bad := func(what string) (ListFilter, error) {
		return ListFilter{}, fmt.Errorf("%w: %s", ErrInvalid, what)
	}
	if len(q.Merchant) > 200 {
		return bad("merchant")
	}
	f := ListFilter{Scope: ListScope(q.Scope), Source: Source(q.Source), Status: Status(q.Status), Visibility: scope.Visibility(q.Visibility),
		Query: q.Query, DocType: q.DocType, Merchant: q.Merchant, TaxCategory: q.Tax, Sort: Sort(q.Sort), CurrentOnly: q.CurrentOnly,
		From: q.From, To: q.To, Cursor: q.Cursor, Limit: q.Limit}
	for _, a := range []struct {
		in  *string
		out **decimal.Decimal
	}{{q.AmountMin, &f.AmountMin}, {q.AmountMax, &f.AmountMax}} {
		if a.in == nil {
			continue
		}
		if !decimalRe.MatchString(*a.in) {
			return bad("amount")
		}
		v, err := decimal.NewFromString(*a.in)
		if err != nil {
			return bad("amount")
		}
		*a.out = &v
	}
	return f, nil
}

// docView is what a document shows to the caller beyond its stored fields.
type docView struct {
	// Effective is the document's date, or (Imported) the day it was imported in the household zone:
	// an upload at 00:30 in Berlin is on that day, not the UTC day before.
	Effective time.Time
	Imported  bool
	Copies    int
	// Total with two decimals.
	Total *string
	// HasOriginal: the file as received is kept. Unlocked: one of the caller's own stored passwords
	// opened it (§9.49, passwords are strictly private: never true for the spouse).
	HasOriginal, Unlocked bool
	// Proposal is the open page clean-up proposal, for its owner only.
	Proposal *PageProposal
	// EPC is the GiroCode found on it.
	EPC *girocode.Found
	// Duplex is the caller's own open or merged pair of it (owner only).
	Duplex *DuplexRef
	// Extracted is the full extraction (GET only: a list leaves it out).
	Extracted map[string]any
}

func viewOf(d Document, sc scope.Scope, loc *time.Location) docView {
	mine := d.OwnerID == sc.UserID
	v := docView{Effective: clock.Day(d.CreatedAt, loc), Imported: true, Copies: max(d.Copies, 1),
		HasOriginal: d.originalBlob != nil, Unlocked: d.PDFUnlocked && mine}
	if d.DocumentDate != nil {
		v.Effective, v.Imported = *d.DocumentDate, false
	}
	if d.Total != nil {
		t := d.Total.StringFixed(2)
		v.Total = &t
	}
	if p := proposalOf(d.PagesProposal); p != nil && mine && d.PagesState != nil && *d.PagesState == PagesProposed {
		v.Proposal = p
	}
	if len(d.EPC) > 0 {
		var f girocode.Found
		if json.Unmarshal(d.EPC, &f) == nil && f.IBAN != "" {
			v.EPC = &f
		}
	}
	if d.Duplex != nil && mine {
		v.Duplex = d.Duplex
	}
	if len(d.Extracted) > 0 {
		var m map[string]any
		if json.Unmarshal(d.Extracted, &m) == nil {
			v.Extracted = m
		}
	}
	return v
}

// relatedRole is how a related record is linked; unnamed links are "related".
func relatedRole(r Related) string {
	if r.Role == "" {
		return "related"
	}
	return r.Role
}
