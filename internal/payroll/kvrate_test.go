package payroll

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestKVContributions(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := uuid.New()
	dp := func(s string) *decimal.Decimal { v := decimal.RequireFromString(s); return &v }
	mk := func(owner uuid.UUID, m time.Month, status SlipStatus, kind PayslipKind, review string, kv *decimal.Decimal) Payslip {
		return Payslip{ID: uuid.New(), OwnerID: owner, Status: status, Review: review, Parser: ParserDATEV,
			PayslipData: PayslipData{Period: time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC), Gross: decimal.NewFromInt(7000),
				KV: kv, Kind: kind, BAV: dp("100")}}
	}
	slips := []Payslip{
		mk(me.UserID, 3, SlipCanonical, PayslipRegular, "", dp("508.59")),
		mk(me.UserID, 1, SlipCanonical, PayslipRegular, "", dp("508.59")),
		mk(me.UserID, 1, SlipDuplicate, PayslipRegular, "", dp("508.59")),
		mk(me.UserID, 2, SlipCanonical, PayslipSupplement, "", dp("40.00")),
		mk(me.UserID, 2, SlipCanonical, PayslipRegular, "net_gt_gross", dp("508.59")),
		mk(me.UserID, 4, SlipCanonical, PayslipRegular, "", nil),
		mk(spouse, 3, SlipCanonical, PayslipRegular, "", dp("400.00")),
	}
	got := kvContributions(slips, me)
	if len(got) != 2 || got[0].Period.Month() != 1 || got[1].Period.Month() != 3 || !got[0].BAV.Equal(decimal.NewFromInt(100)) {
		t.Fatalf("%+v", got)
	}
}
