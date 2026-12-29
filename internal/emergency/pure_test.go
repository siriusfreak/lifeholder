package emergency

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLooksSecret(t *testing.T) {
	secret := []string{"Passwort: hunter2", "password=abc", "PIN 1234", "пин-код: 0000", "Пароль: qwerty",
		"Online-Banking Login: max.muster", "Zugangsdaten: user / pass", "TAN 123456", "cvv 123", "PUK: 12345678",
		"api key = sk_live_abcdefghijklmnopqrstu", "token: abc", "ghp_abcdefghijklmnopqrstuvwxyz0123",
		"abandon ability able about above absent absorb abstract absurd abuse access accident",
		"-----BEGIN RSA PRIVATE KEY-----", "логин - ivan", "seed phrase: word word",
		// A number next to a credential word, a pointer then a value, a second label.
		"пароль от сейфа 1234", "Tresor-Code 4711", "Пароль: в сейфе 1234", "Login: im Tresor, Passwort: hunter2"}
	for _, s := range secret {
		if !LooksSecret(s) {
			t.Errorf("not caught: %q", s)
		}
	}
	plain := []string{"", "Sparkasse Musterstadt, Filiale Marktplatz", "Ordner «Versicherungen», Regal im Flur",
		"Pin-Board in der Küche", "Kündigung per Einschreiben", "Erika Muster, Hausverwaltung", "Login-Seite der Bank",
		"Token-Ring", "Vertragsnummer 12345678", "Tel. 030 123456", "PIN-Brief liegt im Tresor",
		// Where the access is: exactly what the error message asks for.
		"Пароль — в 1Password, мастер-пароль знает Анна", "Zugangsdaten - im Tresor im Schlafzimmer",
		"Login: über die Banking-App", "TAN - per pushTAN-App auf meinem Handy", "Password: see the blue folder"}
	for _, s := range plain {
		if LooksSecret(s) {
			t.Errorf("false alarm: %q", s)
		}
	}
}

func TestCleanFields(t *testing.T) {
	in := []Field{{Key: "provider", Value: " Allianz "}, {Key: "password", Value: "x"}, {Key: "provider", Value: "dup"},
		{Key: "amount", Value: "12.5 EUR"}, {Key: "start", Value: "31.12.2026"}, {Key: "cadence", Value: "Monthly!"},
		{Key: "notice", Value: "3 month monthend"}, {Key: "contract_no", Value: "PIN: 1234"}, {Key: "phone", Value: ""}}
	got := cleanFields(in)
	want := []Field{{Key: "provider", Value: "Allianz"}, {Key: "amount", Value: "12.5 EUR"}, {Key: "notice", Value: "3 month monthend"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSourceKeys(t *testing.T) {
	for k, ok := range map[string]bool{"account:" + uuid.NewString(): true, "manual:x": true, "email:1": false,
		"mail_extraction:1": false, "account:": false, "employer:a\nb": false, "nokey": false} {
		if validSourceKey(k) != ok {
			t.Errorf("%q: %v", k, !ok)
		}
	}
}

func TestDeadmanTimes(t *testing.T) {
	seen := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	days := 30
	s := Settings{DeadmanDays: &days, LastSeenAt: &seen}
	if !s.Armed() || s.target() != scope.Private {
		t.Error("armed")
	}
	if !s.ReleaseAt().Equal(seen.AddDate(0, 0, 30)) || !s.WarnAt().Equal(seen.AddDate(0, 0, 23)) {
		t.Errorf("release %s warn %s", s.ReleaseAt(), s.WarnAt())
	}
	short := 7
	s.DeadmanDays = &short
	if !s.WarnAt().Equal(seen.AddDate(0, 0, 4)) {
		t.Errorf("short warn %s", s.WarnAt())
	}
	s.ReleasedAt = &seen
	if s.Armed() || s.target() != scope.Household {
		t.Error("released")
	}
	if (Settings{}).target() != scope.Household || (Settings{}).ReleaseAt() != nil {
		t.Error("off: shared at once, never released")
	}
}

func TestReviewDue(t *testing.T) {
	day := func(t time.Time) time.Time { return civil(t) }
	first := time.Date(2026, 2, 10, 9, 0, 0, 0, time.UTC)
	if got := reviewDue(Settings{}, first, day, civil(first)); !got.Equal(time.Date(2027, 2, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("first %s", got)
	}
	rev := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if got := reviewDue(Settings{ReviewedOn: &rev}, first, day, rev); !got.Equal(time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("reviewed %s", got)
	}
	// Ticked off in «Дела» without a review: the next cycle comes a year later.
	late := time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC)
	if got := reviewDue(Settings{}, first, day, late); !got.Equal(time.Date(2028, 2, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("rolled %s", got)
	}
}

func TestHourly(t *testing.T) {
	h := hourly{minute: 17}
	if got := h.Next(time.Date(2026, 1, 1, 8, 20, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 1, 9, 17, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
	if got := h.Next(time.Date(2026, 1, 1, 8, 5, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 1, 8, 17, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
}

func TestFieldText(t *testing.T) {
	cases := []struct {
		f    Field
		lang string
		want string
	}{
		{Field{"amount", "12.50 EUR"}, "de", "12,50 €"},
		{Field{"amount", "12.5 USD"}, "en", "12.50 USD"},
		{Field{"cancel_by", "2026-12-31"}, "ru", "31.12.2026"},
		{Field{"cancel_by", "2026-12-31"}, "en", "31 Dec 2026"},
		{Field{"cadence", "monthly"}, "de", "monatlich"},
		{Field{"notice", "3 month monthend"}, "de", "3 Monate zum Monatsende"},
		{Field{"bav", "yes"}, "ru", "да"},
		{Field{"provider", "Allianz"}, "ru", "Allianz"},
	}
	for _, c := range cases {
		if got := fieldText(c.f, c.lang, dict(c.lang)); got != c.want {
			t.Errorf("%+v %s: %q, want %q", c.f, c.lang, got, c.want)
		}
	}
}

// Every language has the same keys, every section and field key has a label, and legal steps are
// complete in each language.
func TestBinderDictionaries(t *testing.T) {
	en := binderDict["en"]
	for _, lang := range BinderLangs {
		d := binderDict[lang]
		for k := range en {
			if _, ok := d[k]; !ok {
				t.Errorf("%s: missing %s", lang, k)
			}
		}
		for k := range d {
			if _, ok := en[k]; !ok {
				t.Errorf("%s: extra %s", lang, k)
			}
		}
		for _, s := range Sections {
			if d["section."+string(s)] == "" {
				t.Errorf("%s: section %s", lang, s)
			}
		}
		for k := range fieldTypes {
			if d["field."+k] == "" {
				t.Errorf("%s: field %s", lang, k)
			}
		}
		steps := legalSteps(lang)
		if len(steps) != 8 || steps[0].Cite != "§ 1358 Abs. 1, 3 BGB" {
			t.Errorf("%s: steps %+v", lang, steps)
		}
	}
}

func TestWriteBinderHTML(t *testing.T) {
	me, partner := uuid.New(), uuid.New()
	gen := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	b := Binder{Lang: "de", GeneratedAt: gen, Owners: []string{"Anna", "Boris"}, Count: 2, HasPrivate: true,
		Sections: []BinderSection{{Section: SectionContacts, Items: []Item{{ID: uuid.New(), OwnerID: me, OwnerName: "Anna",
			Section: SectionContacts, Title: "Hausarzt <Dr. X>", Manual: true, Fields: []Field{{"phone", "030 1234"}}, AsOf: gen}}},
			{Section: SectionAccounts, Items: []Item{{ID: uuid.New(), OwnerID: partner, OwnerName: "Boris", Section: SectionAccounts,
				Title: "Girokonto", Gone: true, AsOf: gen.AddDate(0, -3, 0), Location: "Ordner blau",
				Fields: []Field{{"provider", "Sparkasse"}, {"account_kind", "checking"}}}}}},
		Releases: []Release{{OwnerName: "Boris", ReleasedAt: gen, LastSeenAt: gen.AddDate(0, 0, -30), Days: 30}}}
	var buf bytes.Buffer
	if err := WriteBinderHTML(&buf, b); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"<title>Notfallordner", "Hausarzt &lt;Dr. X&gt;", "Wen anrufen", "Bankkonten und Karten",
		"Girokonto", "Sparkasse", "nicht mehr im Register", "Stand 21.08.2026", "Ordner blau", "§ 1358 Abs. 1, 3 BGB",
		"§ 31 Abs. 1 Satz 1 Nr. 2, § 4 Abs. 1 Satz 3 AufenthG", "116 117", "· Boris", "Durch den Abwesenheits-Schalter geöffnet: Boris",
		"keine Passwörter"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script", "http://", "https://", "<img", "<link"} {
		if strings.Contains(out, bad) {
			t.Errorf("binder carries %q", bad)
		}
	}
	for _, lang := range []string{"ru", "en"} {
		b.Lang = lang
		buf.Reset()
		if err := WriteBinderHTML(&buf, b); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), `<html lang="`+lang+`">`) {
			t.Errorf("%s: lang", lang)
		}
	}
}
