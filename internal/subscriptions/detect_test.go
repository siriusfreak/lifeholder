package subscriptions

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func d(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func amt(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// monthly builds n monthly charges from start on day, with per-charge day shifts and amounts.
func monthly(start string, n int, amount string, shifts ...int) []Point {
	s := d(start)
	out := make([]Point, n)
	for i := range n {
		dt := addMonths(s, i)
		if i < len(shifts) {
			dt = dt.AddDate(0, 0, shifts[i])
		}
		out[i] = Point{ID: uuid.New(), Date: dt, Amount: amt(amount)}
	}
	return out
}

func every(start string, n, stepDays int, amount string) []Point {
	s := d(start)
	out := make([]Point, n)
	for i := range n {
		out[i] = Point{ID: uuid.New(), Date: s.AddDate(0, 0, i*stepDays), Amount: amt(amount)}
	}
	return out
}

func TestDetectCadences(t *testing.T) {
	today := d("2026-11-20")
	jittered := monthly("2026-01-03", 11, "12.99", 0, 2, -1, 3, 0, -2, 1, 4, 0, -3, 2)
	jittered[3].Amount, jittered[7].Amount = amt("13.01"), amt("12.97")
	skipped := monthly("2026-01-15", 11, "9.99")
	skipped = append(skipped[:4], skipped[5:]...) // May missing
	annual := []Point{{uuid.New(), d("2024-12-02"), amt("89.90")}, {uuid.New(), d("2025-12-01"), amt("89.90")}}
	quarterly := []Point{{uuid.New(), d("2026-01-10"), amt("45.00")}, {uuid.New(), d("2026-04-12"), amt("45.00")},
		{uuid.New(), d("2026-07-10"), amt("45.00")}, {uuid.New(), d("2026-10-09"), amt("45.00")}}
	irregular := []Point{{uuid.New(), d("2026-01-03"), amt("12.99")}, {uuid.New(), d("2026-01-20"), amt("12.99")},
		{uuid.New(), d("2026-03-29"), amt("12.99")}, {uuid.New(), d("2026-04-02"), amt("12.99")}, {uuid.New(), d("2026-07-15"), amt("12.99")}}
	tests := []struct {
		name    string
		s       Series
		cadence Cadence // "" = nothing found
		next    string
		lapsed  bool
	}{
		{"monthly exact", Series{Key: "n:netflix", Points: monthly("2026-01-05", 11, "13.99")}, Monthly, "2026-12-05", false},
		{"monthly with day and amount jitter", Series{Key: "n:spotify", Points: jittered}, Monthly, "2026-12-04", false},
		{"monthly with a skipped month", Series{Key: "n:x", Points: skipped}, Monthly, "2026-12-15", false},
		{"annual", Series{Key: "n:prime", Points: annual}, Yearly, "2026-12-02", false},
		{"quarterly", Series{Key: "sepa:DE1:M1", Strong: true, Points: quarterly}, Quarterly, "2027-01-10", false},
		{"weekly", Series{Key: "n:zeitung", Points: every("2026-09-04", 11, 7, "3.50")}, Weekly, "2026-11-20", false},
		{"irregular", Series{Key: "n:shop", Points: irregular}, "", "", false},
		{"two charges only", Series{Key: "n:y", Points: monthly("2026-09-01", 2, "5.00")}, "", "", false},
		{"ended long ago", Series{Key: "n:gym", Points: monthly("2025-01-10", 6, "29.90")}, Monthly, "2025-07-10", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := Detect(tc.s, today)
			if tc.cadence == "" {
				if len(fs) != 0 {
					t.Fatalf("found %+v", fs)
				}
				return
			}
			if len(fs) != 1 {
				t.Fatalf("findings = %d, want 1: %+v", len(fs), fs)
			}
			f := fs[0]
			if f.Cadence != tc.cadence || f.Next.Format(time.DateOnly) != tc.next || f.Lapsed != tc.lapsed {
				t.Fatalf("cadence %s next %s lapsed %v", f.Cadence, f.Next.Format(time.DateOnly), f.Lapsed)
			}
			if f.Confidence <= 0 || f.Confidence > 0.99 {
				t.Errorf("confidence %v", f.Confidence)
			}
		})
	}
}

func TestDetectAmountBandsAndPriceChange(t *testing.T) {
	today := d("2026-11-20")
	// Two subscriptions through PayPal (different amounts and days) and noise purchases.
	netflix := monthly("2026-01-05", 11, "13.99")
	spotify := monthly("2026-01-20", 11, "10.99")
	noise := []Point{{uuid.New(), d("2026-02-11"), amt("54.20")}, {uuid.New(), d("2026-06-30"), amt("7.45")}}
	pts := append(append(append([]Point{}, netflix...), spotify...), noise...)
	fs := Detect(Series{Key: "via:paypal", Points: pts}, today)
	if len(fs) != 2 {
		t.Fatalf("findings = %+v", fs)
	}
	got := map[string]int{}
	for _, f := range fs {
		got[f.Amount.StringFixed(2)] = len(f.Points)
	}
	if got["13.99"] != 11 || got["10.99"] != 11 {
		t.Fatalf("bands: %v", got)
	}
	if fs[0].Key == fs[1].Key || fs[0].Key[:11] != "via:paypal@" {
		t.Errorf("keys %q %q", fs[0].Key, fs[1].Key)
	}

	// A 30 % price increase joins the old band (one subscription, latest amount the new price).
	up := append(monthly("2026-01-08", 8, "9.99"), monthly("2026-09-08", 3, "12.99")...)
	fs = Detect(Series{Key: "n:disney", Points: up}, today)
	if len(fs) != 1 || len(fs[0].Points) != 11 || fs[0].Amount.StringFixed(2) != "12.99" {
		t.Fatalf("price change chain: %+v", fs)
	}
	an := Anomalies(AnomalyInput{Points: fs[0].Points, Cadence: fs[0].Cadence, Next: fs[0].Next}, today)
	if len(an) != 1 || an[0].Kind != EvPriceChanged || an[0].On.Format(time.DateOnly) != "2026-09-08" ||
		an[0].Old.StringFixed(2) != "9.99" || an[0].New.StringFixed(2) != "12.99" {
		t.Fatalf("anomalies %+v", an)
	}
}

func TestDetectStrongVariableAndGroceries(t *testing.T) {
	today := d("2026-11-20")
	bills := monthly("2026-01-28", 10, "80.00")
	for i := range bills {
		bills[i].Amount = amt(fmt.Sprintf("%d.%02d", 55+i*4, i*7))
	}
	fs := Detect(Series{Key: "sepa:DE98ZZZ09999999999:VF-1", Strong: true, Points: bills}, today)
	if len(fs) != 1 || !fs[0].Variable || fs[0].Key != "sepa:DE98ZZZ09999999999:VF-1" || fs[0].Cadence != Monthly {
		t.Fatalf("variable bill: %+v", fs)
	}
	if an := Anomalies(AnomalyInput{Points: fs[0].Points, Cadence: Monthly, Variable: true, Next: fs[0].Next}, today); len(an) != 0 {
		t.Fatalf("variable bills raise %+v", an)
	}
	// Weekly groceries of wildly different amounts are not a subscription.
	groc := every("2026-08-01", 16, 7, "1")
	for i := range groc {
		groc[i].Amount = amt(fmt.Sprintf("%d.%02d", 20+(i*37)%90, i))
	}
	if fs := Detect(Series{Key: "n:rewe", Points: groc}, today); len(fs) != 0 {
		t.Fatalf("groceries: %+v", fs)
	}
}

func TestAnomalies(t *testing.T) {
	today := d("2026-11-20")
	pts := monthly("2026-03-01", 9, "29.90")
	dup := Point{ID: uuid.New(), Date: d("2026-06-02"), Amount: amt("29.90")}
	withDup := append(append(append([]Point{}, pts[:4]...), dup), pts[4:]...)
	tests := []struct {
		name  string
		in    AnomalyInput
		kinds []string
	}{
		{"steady", AnomalyInput{Points: pts, Cadence: Monthly, Next: d("2026-12-01")}, nil},
		{"charged twice", AnomalyInput{Points: withDup, Cadence: Monthly, Next: d("2026-12-01")}, []string{EvChargedTwice}},
		{"missing past grace", AnomalyInput{Points: pts[:8], Cadence: Monthly, Next: d("2026-11-01")}, []string{EvChargeMissing}},
		{"late but within grace", AnomalyInput{Points: pts, Cadence: Monthly, Next: d("2026-11-15")}, nil},
		{"tiny rounding step", AnomalyInput{Points: []Point{{uuid.New(), d("2026-09-01"), amt("29.90")},
			{uuid.New(), d("2026-10-01"), amt("29.93")}}, Cadence: Monthly}, nil},
		{"price down is no alarm", AnomalyInput{Points: []Point{{uuid.New(), d("2026-09-01"), amt("29.90")},
			{uuid.New(), d("2026-10-01"), amt("24.90")}}, Cadence: Monthly}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			an := Anomalies(tc.in, today)
			if len(an) != len(tc.kinds) {
				t.Fatalf("anomalies %+v, want %v", an, tc.kinds)
			}
			for i, k := range tc.kinds {
				if an[i].Kind != k {
					t.Errorf("%d: %s, want %s", i, an[i].Kind, k)
				}
			}
		})
	}
	an := Anomalies(AnomalyInput{Points: withDup, Cadence: Monthly}, today)
	if an[0].On.Format(time.DateOnly) != "2026-06-02" {
		t.Errorf("double charge on %s", an[0].On.Format(time.DateOnly))
	}
	missing := Anomalies(AnomalyInput{Points: pts[:7], Cadence: Monthly, Next: d("2026-10-01")}, today)
	if missing[0].On.Format(time.DateOnly) != "2026-10-01" {
		t.Errorf("missing on %s", missing[0].On.Format(time.DateOnly))
	}
}

func TestSeriesKey(t *testing.T) {
	tests := []struct {
		name       string
		in         BookingIn
		key, label string
		strong, ok bool
	}{
		{"sepa mandate", BookingIn{Name: "Vodafone GmbH", CreditorID: "de98zzz09999999999", MandateRef: "VF-1"},
			"sepa:DE98ZZZ09999999999:VF-1", "Vodafone GmbH", true, true},
		{"paypal with receipt", BookingIn{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", CreditorID: "LU96ZZZ0000000000000000058",
			ViaMerchant: "Netflix"}, "via:paypal:netflix", "Netflix · PayPal", false, true},
		{"paypal purpose", BookingIn{Name: "PayPal Europe", Purpose: "1000000000001 PP.0000.PP . Spotify AB, Ihr Einkauf bei Spotify AB"},
			"via:paypal:spotify", "Spotify AB · PayPal", false, true},
		{"card descriptor", BookingIn{Name: "PAYPAL *DISNEYPLUS"}, "via:paypal:disneyplus", "DISNEYPLUS · PayPal", false, true},
		{"card descriptor with reference", BookingIn{Name: "PAYPAL *FOO*P4A1B2C3"}, "via:paypal:foo", "FOO · PayPal", false, true},
		{"card descriptor with spaced reference", BookingIn{Name: "PAYPAL *SPOTIFY *P4A1B2C3", MerchantKey: "spotify"},
			"via:paypal:spotify", "SPOTIFY · PayPal", false, true},
		{"paypal unknown", BookingIn{Name: "PayPal Europe"}, "via:paypal", "PayPal", false, true},
		{"klarna", BookingIn{Name: "Klarna Bank AB"}, "via:klarna", "Klarna", false, true},
		{"merchant key", BookingIn{Name: "NETFLIX.COM 866-579", MerchantKey: "netflix", MerchantName: "Netflix"},
			"m:netflix", "Netflix", false, true},
		{"standing order rent", BookingIn{Name: "Hausverwaltung Schmidt", IBAN: "DE02 1203 0000 0000 2020 51"},
			"iban:DE02120300000000202051", "Hausverwaltung Schmidt", true, true},
		{"name only", BookingIn{Name: "McFit GmbH 4711 Berlin"}, "n:mcfit berlin", "McFit GmbH 4711 Berlin", false, true},
		{"nothing", BookingIn{}, "", "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, label, strong, ok := SeriesKey(tc.in)
			if key != tc.key || label != tc.label || strong != tc.strong || ok != tc.ok {
				t.Fatalf("got %q %q %v %v", key, label, strong, ok)
			}
		})
	}
}

func TestGuessCategoryAndTaxHint(t *testing.T) {
	for name, want := range map[string]Category{"Netflix International B.V.": "streaming", "Telekom Deutschland GmbH": "telecom",
		"HUK-COBURG Haftpflicht": "insurance", "Rundfunk ARD, ZDF, DRadio": "broadcast", "McFit": "fitness",
		"Vattenfall Europe Sales": "utilities", "Unknown Ltd": "other"} {
		if got := GuessCategory(name, ""); got != want {
			t.Errorf("%q → %s, want %s", name, got, want)
		}
	}
	if got := GuessCategory("Hausverwaltung X", "housing.rent"); got != "rent" {
		t.Errorf("rent: %s", got)
	}
	if got := GuessCategory("Some Payee", "subscriptions.software"); got != "software" {
		t.Errorf("finance key: %s", got)
	}
	if k, s := TaxHint("insurance", "HUK Haftpflicht"); k != TaxVorsorge || !s.Equal(decimal.NewFromInt(1)) {
		t.Errorf("liability: %s %s", k, s)
	}
	if k, _ := TaxHint("insurance", "Hausratversicherung"); k != "" {
		t.Errorf("contents insurance is not deductible: %s", k)
	}
	if k, s := TaxHint("telecom", "Telekom"); k != TaxWerbungskosten || s.String() != "0.2" {
		t.Errorf("telecom: %s %s", k, s)
	}
	// Statutory health insurance is on the Lohnsteuerbescheinigung: no hint, and the reason.
	for _, name := range []string{"Techniker Krankenkasse", "AOK Nordost", "BARMER", "DAK-Gesundheit", "BKK firmus", "TK-Krankenkasse"} {
		if k, _ := TaxHint("insurance", name); k != "" || TaxHintReason("insurance", name) != HintReasonPayroll {
			t.Errorf("GKV %q: hint %s, reason %q", name, k, TaxHintReason("insurance", name))
		}
	}
	for _, name := range []string{"TK Maxx", "HUK Haftpflicht", "Barmenia Zahnzusatz", "Bkkasse"} {
		if r := TaxHintReason("insurance", name); r != "" {
			t.Errorf("%q is no GKV: %q", name, r)
		}
	}
}

func TestCadenceMath(t *testing.T) {
	if got := Monthly.Next(d("2026-01-31"), 31); got.Format(time.DateOnly) != "2026-02-28" {
		t.Errorf("31 Jan + 1 month = %s", got.Format(time.DateOnly))
	}
	if got := Monthly.Next(d("2026-02-28"), 31); got.Format(time.DateOnly) != "2026-03-31" {
		t.Errorf("anchor 31 after Feb = %s", got.Format(time.DateOnly))
	}
	if got := Weekly.PerMonth().Mul(amt("12")).Round(2).String(); got != "52" {
		t.Errorf("weekly per month %s", got)
	}
	if got := Yearly.PerMonth().Mul(amt("120")).Round(2).String(); got != "10" {
		t.Errorf("yearly per month %s", got)
	}
}

// TestAnomaliesForeignCurrencyNoise: a service billed in a foreign currency charges a few cents
// more or less every month; an uptick the next charge does not repeat is no price rise, a held
// one is (audit 2026-11).
func TestAnomaliesForeignCurrencyNoise(t *testing.T) {
	today := d("2026-11-20")
	amounts := []string{"21.40", "21.72", "21.35", "21.81", "21.50", "21.93", "21.44", "21.66"}
	var pts []Point
	for i, a := range amounts {
		pts = append(pts, Point{ID: uuid.New(), Date: d(fmt.Sprintf("2026-%02d-06", i+3)), Amount: amt(a)})
	}
	if an := Anomalies(AnomalyInput{Points: pts, Cadence: Monthly}, today); len(an) != 0 {
		t.Errorf("noise raised %+v", an)
	}
	// The last charge of a real rise waits for the next one.
	up := append(monthly("2026-03-01", 6, "9.99"), Point{ID: uuid.New(), Date: d("2026-09-01"), Amount: amt("12.99")})
	if an := Anomalies(AnomalyInput{Points: up, Cadence: Monthly}, today); len(an) != 0 {
		t.Errorf("unconfirmed rise raised %+v", an)
	}
	up = append(up, Point{ID: uuid.New(), Date: d("2026-10-01"), Amount: amt("12.99")})
	if an := Anomalies(AnomalyInput{Points: up, Cadence: Monthly}, today); len(an) != 1 || an[0].On.Format(time.DateOnly) != "2026-09-01" {
		t.Errorf("held rise: %+v", an)
	} else if an[0].Seen.Format(time.DateOnly) != "2026-10-01" {
		t.Errorf("rise seen %v, want the confirming charge", an[0].Seen)
	}
}

func TestAnomaliesLongCadenceRise(t *testing.T) {
	today := d("2026-11-20")
	// A yearly plan's rise is news at the first new price, not a year later.
	yearly := []Point{{ID: uuid.New(), Date: d("2025-11-10"), Amount: amt("49.00")},
		{ID: uuid.New(), Date: d("2026-11-10"), Amount: amt("59.00")}}
	an := Anomalies(AnomalyInput{Points: yearly, Cadence: Yearly}, today)
	if len(an) != 1 || an[0].Kind != EvPriceChanged || an[0].On.Format(time.DateOnly) != "2026-11-10" || !an[0].Seen.IsZero() {
		t.Errorf("yearly rise: %+v", an)
	}
	quarterly := []Point{{ID: uuid.New(), Date: d("2026-02-01"), Amount: amt("30.00")},
		{ID: uuid.New(), Date: d("2026-05-01"), Amount: amt("30.00")},
		{ID: uuid.New(), Date: d("2026-08-01"), Amount: amt("33.00")}}
	if an := Anomalies(AnomalyInput{Points: quarterly, Cadence: Quarterly}, today); len(an) != 1 || an[0].On.Format(time.DateOnly) != "2026-08-01" {
		t.Errorf("quarterly rise: %+v", an)
	}
}
