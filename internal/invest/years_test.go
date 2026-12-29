package invest

import (
	"strconv"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLedgerYearEndValue(t *testing.T) {
	evs := []Event{
		ev(KindBuy, stockX, "2023-03-01", "10", "-1000", "1"), // cost 1001
		ev(KindBuy, etfW, "2024-05-02", "20", "-2000", ""),    // cost 2000
		ev(KindSell, stockX, "2024-06-03", "4", "520", "1"),   // proceeds 519
		ev(KindBuy, stockX, "2026-02-01", "1", "-130", ""),
	}
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2024-12-30"), PriceEUR: d("110")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-11-01"), PriceEUR: d("150")}) // today's price, never a past year's
	l := Replay(foreign, evs, prices, day("2026-11-20"))

	if l.FirstYear() != 2023 {
		t.Errorf("first year = %d", l.FirstYear())
	}
	eqDec(t, "bought 2024", l.Year(2024).Bought, "2000")
	eqDec(t, "sold 2024", l.Year(2024).Sold, "519")
	eqDec(t, "bought 2023", l.Year(2023).Bought, "1001")

	// 2023: the stock without any year-end price counts at cost.
	v := l.YearEndValue(2023)
	if !v.Known || v.Positions != 1 || v.AtCost != 1 {
		t.Fatalf("2023 = %+v", v)
	}
	eqDec(t, "2023 value", v.ValueEUR, "1001")
	// 2024: the ETF at its 30 December mark, the stock (6 left, cost 600.60) still at cost.
	v = l.YearEndValue(2024)
	if v.Positions != 2 || v.AtCost != 1 {
		t.Fatalf("2024 = %+v", v)
	}
	eqDec(t, "2024 value", v.ValueEUR, "2800.6") // 20 × 110 + 600.60
	eqDec(t, "2024 cost", v.CostEUR, "2600.6")
	// 2025: nothing priced near its end; the November 2026 mark is not used.
	v = l.YearEndValue(2025)
	if v.AtCost != 2 {
		t.Fatalf("2025 = %+v", v)
	}
	eqDec(t, "2025 value", v.ValueEUR, "2600.6")
	// The running year and years before the first event have no year end.
	if l.YearEndValue(2026).Known || l.YearEndValue(2022).Known {
		t.Error("year end of the running year or before the account")
	}

	// A trade in late December prices the year end when there is no mark.
	l = Replay(foreign, []Event{
		ev(KindBuy, stockU, "2025-01-10", "10", "-1000", ""),
		ev(KindBuy, stockU, "2025-12-22", "1", "-120", ""),
	}, PriceBook{}, day("2026-11-20"))
	v = l.YearEndValue(2025)
	if v.AtCost != 0 {
		t.Fatalf("trade-priced = %+v", v)
	}
	eqDec(t, "trade-priced value", v.ValueEUR, "1320")

	// Year boundary: a buy on 31 December is held at that year end, a sale on 1 January is not
	// in it; the next year end (no activity after) holds nothing but is known.
	l = Replay(foreign, []Event{
		ev(KindBuy, stockU, "2024-12-31", "10", "-1000", ""),
		ev(KindSell, stockU, "2025-01-01", "10", "1010", ""),
	}, PriceBook{}, day("2026-11-20"))
	if v := l.YearEndValue(2024); v.Positions != 1 || v.AtCost != 0 {
		t.Errorf("31.12 buy = %+v", v)
	}
	if v := l.YearEndValue(2025); !v.Known || v.Positions != 0 || !v.ValueEUR.IsZero() {
		t.Errorf("after the 1.1 sale = %+v", v)
	}
	eqDec(t, "sold on 1.1 in its year", l.Year(2025).Sold, "1010")
	eqDec(t, "nothing sold in 2024", l.Year(2024).Sold, "0")

	if l := Replay(foreign, nil, PriceBook{}, day("2026-11-20")); l.FirstYear() != 0 {
		t.Errorf("empty ledger first year = %d", l.FirstYear())
	}
}

// seedYearsAccount creates an account of s with the given events (kind, date, qty, amount EUR) in
// one instrument and refreshes its positions.
func seedYearsAccount(t *testing.T, f *fixture, s scope.Scope, ref, isin string, domestic bool, evs [][4]string) Account {
	t.Helper()
	acct, _, err := f.svc.CreateAccount(ctx, s, CreateAccountInput{Broker: BrokerOther, AccountRef: ref, Label: ref, Domestic: &domestic})
	if err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		inst, err := upsertInstrument(ctx, tx, s, InstrumentInfo{ISIN: isin, Name: "Test " + ref, Currency: "EUR", Kind: InstrumentStock})
		if err != nil {
			return err
		}
		for _, e := range evs {
			if _, err := tx.Exec(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, instrument_id, kind,
				trade_date, quantity, currency, amount, fx_rate, amount_eur, description, source, source_id, raw)
				VALUES ($1, $2, 'private', $3, $4, $5, $6, NULLIF($7, '')::numeric, 'EUR', $8::numeric, 1, $8::numeric, $5, 'manual', $9, '{}')`,
				s.UserID, s.HouseholdID, acct.ID, inst, e[0], e[1], e[2], e[3], uuid.NewString()); err != nil {
				return err
			}
		}
		if err := upsertPrice(ctx, tx, s, inst, scope.Private, day("2024-12-30"), d("12"), SourceManual); err != nil {
			return err
		}
		return f.svc.refreshPositions(ctx, tx, s, acct, "user")
	})
	if err != nil {
		t.Fatal(err)
	}
	return acct
}

func TestYearsScopes(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	// A's private depot: bought 2024, dividend and partial sale 2025.
	seedYearsAccount(t, f, a, "a-private", "XS0000000A10", false, [][4]string{
		{"buy", "2024-03-01", "100", "-1000"},
		{"dividend", "2025-06-01", "", "50"},
		{"sell", "2025-09-01", "50", "700"},
		// Shares delivered by another broker without any value: counted, not valued.
		{"transfer_in", "2025-08-01", "2", "0"},
	})
	// A's depot shared with the household: bought 2025.
	shared := seedYearsAccount(t, f, a, "a-shared", "XS0000000B20", true, [][4]string{
		{"buy", "2025-02-01", "10", "-500"},
		{"dividend", "2026-03-01", "", "20"},
		{"transfer_in", "2026-05-01", "5", "250"}, // a stock award with its value
	})
	if _, err := f.svc.UpdateAccount(ctx, a, shared.ID, AccountPatch{Visibility: new(scope.Household)}); err != nil {
		t.Fatal(err)
	}
	// B's own private depot: bought 2026.
	seedYearsAccount(t, f, b, "b-private", "XS0000000C30", false, [][4]string{
		{"buy", "2026-04-01", "5", "-300"},
		{"transfer_in", "2026-06-01", "1", "0"},
	})

	type want struct {
		years               []int
		bought2025, div2025 string
		bought2026          string
		withholding         bool
		// transfers in: 2025 count / unpriced, 2026 value / count / unpriced
		tr2025, tr2025Unpriced int
		trIn2026               string
		tr2026, tr2026Unpriced int
	}
	cases := []struct {
		name string
		s    scope.Scope
		ls   ListScope
		want want
	}{
		{"A all", a, ListAll, want{[]int{2026, 2025, 2024}, "500", "50", "0", true, 1, 1, "250", 1, 0}},
		{"A mine", a, ListMine, want{[]int{2026, 2025, 2024}, "500", "50", "0", true, 1, 1, "250", 1, 0}},
		{"A household", a, ListHousehold, want{[]int{2026, 2025}, "500", "0", "0", true, 0, 0, "250", 1, 0}},
		// The spouse sees her own account and the shared one, never A's private depot.
		{"B all", b, ListAll, want{[]int{2026, 2025}, "500", "0", "300", true, 0, 0, "250", 2, 1}},
		{"B mine", b, ListMine, want{[]int{2026}, "0", "0", "300", false, 0, 0, "0", 1, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := f.svc.Years(ctx, tc.s, tc.ls)
			if err != nil {
				t.Fatal(err)
			}
			var years []int
			rows := map[int]YearRow{}
			for _, r := range rep.Rows {
				years = append(years, r.Year)
				rows[r.Year] = r
			}
			if len(years) != len(tc.want.years) {
				t.Fatalf("years = %v, want %v", years, tc.want.years)
			}
			for i := range years {
				if years[i] != tc.want.years[i] {
					t.Fatalf("years = %v, want %v", years, tc.want.years)
				}
			}
			if rep.Withholding != tc.want.withholding {
				t.Errorf("withholding = %v", rep.Withholding)
			}
			if r, ok := rows[2025]; ok {
				eqDec(t, "bought 2025", r.Bought, tc.want.bought2025)
				eqDec(t, "dividends 2025", r.Dividends, tc.want.div2025)
				if tr := r.Transfers; tr.InCount != tc.want.tr2025 || tr.Unpriced != tc.want.tr2025Unpriced ||
					!tr.In.IsZero() || tr.OutCount != 0 {
					t.Errorf("2025 transfers = %+v", tr)
				}
			}
			eqDec(t, "bought 2026", rows[2026].Bought, tc.want.bought2026)
			tr := rows[2026].Transfers
			eqDec(t, "transfers in 2026", tr.In, tc.want.trIn2026)
			if tr.InCount != tc.want.tr2026 || tr.Unpriced != tc.want.tr2026Unpriced {
				t.Errorf("2026 transfers = %+v", tr)
			}
			if !rows[2026].Current || rows[years[len(years)-1]].Current && len(years) > 1 {
				t.Errorf("current flags: %+v", rep.Rows)
			}
		})
	}

	// A's own figures per year, and the same numbers as the summary and the income report.
	rep, err := f.svc.Years(ctx, a, ListMine)
	if err != nil {
		t.Fatal(err)
	}
	r24, r25 := rep.Rows[2], rep.Rows[1]
	eqDec(t, "2024 bought", r24.Bought, "1000")
	// 31.12.2024: 100 units at the 30 December mark of 12.
	eqDec(t, "2024 value", r24.ValueEUR, "1200")
	if r24.AtCost != 0 || r24.Positions != 1 {
		t.Errorf("2024 row = %+v", r24)
	}
	eqDec(t, "2025 sold", r25.Sold, "700")
	eqDec(t, "2025 realized", r25.Realized, "200") // 700 − 50 × 10
	// 31.12.2025: no year-end prices, so both depots count at cost (50 × 10 + 500).
	eqDec(t, "2025 value", r25.ValueEUR, "1000")
	if r25.AtCost != 2 {
		t.Errorf("2025 at cost = %d", r25.AtCost)
	}
	eqDec(t, "2025 allowance", r25.ExemptionAllowance, "1000")
	for _, r := range rep.Rows {
		sum, err := f.svc.Summary(ctx, a, ListMine, r.Year)
		if err != nil {
			t.Fatal(err)
		}
		inc, err := f.svc.Income(ctx, a, ListMine, r.Year)
		if err != nil {
			t.Fatal(err)
		}
		eqDec(t, "dividends vs summary", r.Dividends, sum.DividendsEUR.String())
		eqDec(t, "realized vs summary", r.Realized, sum.RealizedEUR.String())
		eqDec(t, "exemption vs summary", r.ExemptionUsed, sum.ExemptionUsed.String())
		eqDec(t, "value vs summary", r.ValueEUR, sum.ValueEUR.String())
		if sum.YearEnd == r.Current {
			t.Errorf("%d: summary year_end = %v", r.Year, sum.YearEnd)
		}
		realized := inc.Accounts[0].Realized.Add(inc.Accounts[1].Realized)
		eqDec(t, "realized vs income", r.Realized, realized.String())
	}
	// Every scope (the spouse's included): each row is the KPI row and the income report of its year.
	for _, sc := range []struct {
		name string
		s    scope.Scope
		ls   ListScope
	}{{"A all", a, ListAll}, {"A household", a, ListHousehold}, {"B all", b, ListAll}, {"B mine", b, ListMine}} {
		rep, err := f.svc.Years(ctx, sc.s, sc.ls)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rep.Rows {
			sum, err := f.svc.Summary(ctx, sc.s, sc.ls, r.Year)
			if err != nil {
				t.Fatal(err)
			}
			inc, err := f.svc.Income(ctx, sc.s, sc.ls, r.Year)
			if err != nil {
				t.Fatal(err)
			}
			var realized, withheld, vp, wht decimal.Decimal
			for _, acc := range inc.Accounts {
				realized = realized.Add(acc.Realized)
				withheld = withheld.Add(acc.Income.Withheld.Total)
				wht = wht.Add(acc.Income.Lines.ForeignTaxPaid)
				for _, fl := range acc.Income.Lines.Funds {
					vp = vp.Add(fl.Vorabpauschale)
				}
			}
			label := func(what string) string { return sc.name + " " + strconv.Itoa(r.Year) + " " + what }
			eqDec(t, label("dividends"), r.Dividends, sum.DividendsEUR.String())
			eqDec(t, label("quellensteuer"), r.ForeignTaxPaid, sum.ForeignTaxPaid.String())
			eqDec(t, label("quellensteuer income"), r.ForeignTaxPaid, wht.String())
			eqDec(t, label("realized"), r.Realized, sum.RealizedEUR.String())
			eqDec(t, label("realized income"), r.Realized, realized.String())
			eqDec(t, label("withheld income"), r.Withheld, withheld.String())
			eqDec(t, label("vorabpauschale income"), r.Vorabpauschale, vp.String())
			eqDec(t, label("exemption used"), r.ExemptionUsed, sum.ExemptionUsed.String())
			eqDec(t, label("allowance"), r.ExemptionAllowance, sum.ExemptionAllowance.String())
			eqDec(t, label("value"), r.ValueEUR, sum.ValueEUR.String())
			if sum.YearEnd == r.Current || (!r.Current && sum.ValuedAtCost != r.AtCost) {
				t.Errorf("%s: summary year_end %v at cost %d, row %+v", label(""), sum.YearEnd, sum.ValuedAtCost, r)
			}
		}
	}

	// A past year's summary never shows today's value.
	sum, err := f.svc.Summary(ctx, a, ListMine, 2024)
	if err != nil {
		t.Fatal(err)
	}
	if !sum.YearEnd || sum.Positions != 1 || sum.ValuedAtCost != 0 || len(sum.ByBroker) != 1 {
		t.Errorf("2024 summary = %+v", sum)
	}
	eqDec(t, "2024 summary value", sum.ValueEUR, "1200")

	if _, err := f.svc.Summary(ctx, a, ListMine, 1999); err == nil {
		t.Error("summary of 1999")
	}
	// A household without any events has no years.
	empty := newFixture(t)
	if rep, err := empty.svc.Years(ctx, empty.hh.A, ListAll); err != nil || len(rep.Rows) != 0 {
		t.Errorf("empty = %+v %v", rep, err)
	}
}

func TestLedgerTransferFlows(t *testing.T) {
	withPrice := ev(KindTransferIn, stockU, "2024-03-10", "10", "1500", "") // recorded amount
	unitPrice := ev(KindTransferIn, stockX, "2024-05-02", "4", "0", "")     // unit price only
	unitPrice.Price, unitPrice.FXRate = d("25"), d("0.5")                   // 4 × 25 × 0.5 = 50
	atMarket := ev(KindTransferIn, etfW, "2024-07-01", "5", "0", "")        // a mark 3 days later
	noPrice := ev(KindTransferIn, bondB, "2024-09-01", "2", "0", "")        // nothing known
	lots := ev(KindTransferIn, etfM, "2024-10-01", "3", "0", "")            // the owner's lots
	lots.Lots = []TransferLot{
		{Quantity: d("2"), CostKnown: true, CostEUR: d("180")},
		{Quantity: d("1")}, // cost unknown, no market price: open
	}
	out := ev(KindTransferOut, stockU, "2025-02-01", "4", "0", "") // 4 of the 10 at 150
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2024-07-04"), PriceEUR: d("100")})
	prices.Add(bondB.ID, PriceMark{AsOf: day("2024-10-01"), PriceEUR: d("99")}) // a month off: not used
	l := Replay(foreign, []Event{withPrice, unitPrice, atMarket, noPrice, lots, out}, prices, day("2026-11-20"))

	f := l.Year(2024).Transfers(nil)
	// 1500 + 50 + 5 × 100 + 180; the bond and the unknown lot are without a price.
	eqDec(t, "2024 in", f.In, "2230")
	if f.InCount != 5 || f.OutCount != 0 || f.AtMarket != 1 || f.Unpriced != 2 {
		t.Errorf("2024 flow = %+v", f)
	}
	f = l.Year(2025).Transfers(nil)
	eqDec(t, "2025 out at the lots' cost", f.Out, "600")
	if f.InCount != 0 || f.OutCount != 1 || f.Unpriced != 0 {
		t.Errorf("2025 flow = %+v", f)
	}
	// Transfers are neither buys nor sales.
	eqDec(t, "2024 bought", l.Year(2024).Bought, "0")
	eqDec(t, "2025 sold", l.Year(2025).Sold, "0")

	// An internal transfer counts in its year unless the other account is in the same report.
	other := uuid.New()
	internalOut := ev(KindTransferOut, stockU, "2025-03-01", "2", "0", "")
	internalOut.Linked, internalOut.LinkedAccount = new(uuid.New()), &other
	l = Replay(foreign, []Event{withPrice, internalOut}, PriceBook{}, day("2026-11-20"))
	eqDec(t, "internal out alone", l.Year(2025).Transfers(nil).Out, "300")
	if f := l.Year(2025).Transfers(func(a uuid.UUID) bool { return a == other }); f.OutCount != 0 || !f.Out.IsZero() {
		t.Errorf("internal out with both sides = %+v", f)
	}
	// A transfer_out of more than was held: the missing units have no value.
	l = Replay(foreign, []Event{ev(KindTransferOut, stockX, "2025-01-05", "3", "0", "")}, PriceBook{}, day("2026-11-20"))
	if f := l.Year(2025).Transfers(nil); f.OutCount != 1 || f.Unpriced != 1 || !f.Out.IsZero() {
		t.Errorf("oversold transfer = %+v", f)
	}
}
