package equateplus

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// Reader reads EquatePlus's files: the plugin's invest.PlanReader. Its methods are pure parsers.
type Reader struct{}

var _ invest.PlanReader = Reader{}

// ReadPlan reads an upload: the «Completed transactions» workbook (a zip), an allocations download
// (its header says which), or else the transaction history.
func (Reader) ReadPlan(data []byte, opt invest.EquatePlusOptions) (invest.PlanFile, error) {
	if IsWorkbook(data) {
		orders, err := ReadOrders(data)
		if err != nil {
			return invest.PlanFile{}, err
		}
		return invest.PlanFile{Kind: invest.PlanOrders, Orders: orders}, nil
	}
	if IsAllocations(data) {
		a, err := parseAllocations(data)
		if err != nil {
			return invest.PlanFile{}, err
		}
		return invest.PlanFile{Kind: invest.PlanAllocations, Allocations: &a}, nil
	}
	f, err := ReadHistory(data, opt)
	if err != nil {
		return invest.PlanFile{}, err
	}
	return invest.PlanFile{Kind: invest.PlanHistory, History: &f}, nil
}

// ReadAllocations reads an allocations download; ok is false when data is none.
func (Reader) ReadAllocations(data []byte) (invest.EquatePlusAllocations, bool, error) {
	if !IsAllocations(data) {
		return invest.EquatePlusAllocations{}, false, nil
	}
	a, err := parseAllocations(data)
	return a, true, err
}

// ReadSchedule reads the «Upcoming asset availability» download.
func (Reader) ReadSchedule(data []byte) ([]invest.UpcomingVest, error) { return ReadSchedule(data) }

// ReadConfirmation reads a Computershare «Confirmation of transfer» from its text layer.
func (Reader) ReadConfirmation(pages []string) (invest.EquatePlusTransfer, bool, error) {
	return ReadConfirmation(pages)
}

// Extraction is the LLM task of the plan's other PDFs (equateplus_pdf.v1).
func (Reader) Extraction() invest.PlanExtraction { return Extraction() }

// ReadExtraction checks the extractor's answer and turns it into rows.
func (Reader) ReadExtraction(raw json.RawMessage, documentID uuid.UUID, defISIN string) (invest.EquatePlusFile, error) {
	return ReadExtraction(raw, documentID, defISIN)
}

// currencyPattern is an ISO 4217 code.
var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// parseDecimal reads "1234.56", "1.234,56", "1,234.56", "-12,5" and "" (zero, false).
func parseDecimal(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, " ", ""))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" || s == "-" {
		return decimal.Zero, false
	}
	comma, dot := strings.LastIndex(s, ","), strings.LastIndex(s, ".")
	switch {
	case comma >= 0 && dot >= 0 && comma > dot:
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	case comma >= 0 && dot >= 0:
		s = strings.ReplaceAll(s, ",", "")
	case comma >= 0:
		s = strings.Replace(s, ",", ".", 1)
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

func truncate(s string, n int) string {
	r := []rune(strings.ToValidUTF8(strings.TrimSpace(s), ""))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
