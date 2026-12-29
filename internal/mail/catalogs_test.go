package mail

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The module's tests run with the German pack's mail catalogues, read from the pack's data folder
// (a core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

// germanCatalogs loads packs/de/data/mail with the kinds this package declares.
func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/mail"), "packs/de/data/mail/")
	if err != nil {
		panic(err)
	}
	return s
}

// withLexicon runs the test with l bound instead of the German catalogues.
func withLexicon(t *testing.T, l *lexicon) {
	t.Helper()
	prev := active.Load()
	active.Store(l)
	t.Cleanup(func() { active.Store(prev) })
}

// TestGermanMailCatalogues: every pattern a reader uses is in the German pack, compiles with the
// groups its reader reads, and every file is of a mail kind.
func TestGermanMailCatalogues(t *testing.T) {
	s := germanCatalogs()
	if got := s.Kinds(); !slices.Equal(got, []string{"mail.freemail", "mail.patterns", "mail.senders"}) {
		t.Errorf("kinds %v", got)
	}
	l, err := newLexicon(s)
	if err != nil {
		t.Fatal(err)
	}
	for key := range mailPatterns {
		if _, ok := l.re[key]; !ok {
			t.Errorf("the German pack has no pattern %s", key)
		}
	}
	if len(l.senders) != 21 || !l.freemail["gmx.de"] || !l.freemail["gmail.com"] || !l.freemail["yandex.ru"] {
		t.Errorf("%d senders, freemail %v", len(l.senders), l.freemail)
	}
	if l.sql[patSubscriptionWords] == "" || l.sql[patApplicationWords] == "" {
		t.Error("the SQL pre-filters are missing")
	}
}

// TestLexiconRefusesBadPatterns: a pattern that does not compile, has other groups than its reader
// reads, or names a pattern no file gives stops the binding.
func TestLexiconRefusesBadPatterns(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"syntax":  {`{key: payables.due_now, pattern: '(?i)(unclosed'}`, "missing closing )"},
		"groups":  {`{key: payables.card_last4, pattern: '\d{4}'}`, "0 capturing groups, the reader reads 1"},
		"missing": {`{key: payables.due_dmy, pattern: '{{payables.nothing}}(\d)(\d)(\d)'}`, `references "payables.nothing"`},
		"unknown": {`{key: payables.due_never, pattern: 'x'}`, "no reader uses this pattern"},
	} {
		t.Run(name, func(t *testing.T) {
			data := "catalog: mail.patterns\nschema: 1\nversion: 2026-12-26\nentries:\n  - " + tc.yaml + "\n"
			r := catalog.NewRegistry()
			r.Declare(patternsKind)
			s, err := r.Load(mapFS("p.yaml", data), "")
			if err == nil {
				_, err = newLexicon(s)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestNeutralMail: without a pack the readers know no senders and read no signals; the core's and
// the languages' freemail providers still make a person's mail personal, and a promotion goes to
// the LLM instead of being taken for a newsletter.
func TestNeutralMail(t *testing.T) {
	withLexicon(t, neutralLexicon)
	if got := classifyByRules(ruleInput{FromAddr: "info@dkb.de", SenderVerified: true}); got.Final || got.Merchant != "" {
		t.Errorf("a German bank without the German pack: %+v", got)
	}
	if got := classifyByRules(ruleInput{FromAddr: "a@gmail.com"}); got.Kind != KindPersonal || !got.Final {
		t.Errorf("gmail: %+v", got)
	}
	if got := classifyByRules(ruleInput{FromAddr: "a@mail.ru"}); got.Kind != KindPersonal {
		t.Errorf("a Russian provider (language data): %+v", got)
	}
	promo := ruleInput{FromAddr: "news@shop.example", Subject: "Neue Kollektion", ListUnsubscribe: true,
		Labels: []string{"CATEGORY_PROMOTIONS"}}
	if got := classifyByRules(promo); got.Final || got.Kind != KindOffer {
		t.Errorf("a promotion without deal words to read: %+v", got)
	}
	issue := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if d := FindDueDate("Zahlbar bis 15.12.2026", issue); d != nil {
		t.Errorf("due date %v", d)
	}
	if _, ok := ReadSignal("Kündigungsbestätigung", "", issue); ok {
		t.Error("a signal without wordlists")
	}
	if _, ok := ReadApplicationSignal("Ihre Bewerbung als Entwickler"); ok {
		t.Error("an application without wordlists")
	}
	if FindPaymentHint("Zahlungsart: PayPal") != "" || FindCardLast4("card ending in 1234") != "" || FindPaidStated("bereits bezahlt") {
		t.Error("payment facts without wordlists")
	}
	// The language data stays: a forward is unwrapped and its date read.
	f, ok := unwrapForward("WG: Buchung", "---------- Weitergeleitete Nachricht ---------\nVon: Office <noreply@office.example>\n"+
		"Datum: Mi., 5. März 2025 um 09:12\nBetreff: Buchung\n\nText")
	if !ok || f.FromAddr != "noreply@office.example" || f.Date.Day() != 5 || f.Date.Month() != time.March {
		t.Errorf("forward %+v %v", f, ok)
	}
}

// TestMailLanguageCatalogues: the core's language data gives what the readers knew before it was
// data: the forward headers of five languages, the month names of three, and the named-date
// grammar over the English and German names.
func TestMailLanguageCatalogues(t *testing.T) {
	if got := langMail.tags(nil); !slices.Equal(got, []string{"de", "en", "es", "fr", "ru"}) {
		t.Errorf("languages %v", got)
	}
	want := map[string]string{
		"from": "from", "von": "from", "от": "from", "de": "from",
		"date": "date", "sent": "date", "datum": "date", "gesendet": "date", "дата": "date", "отправлено": "date", "envoyé": "date",
		"subject": "subject", "betreff": "subject", "тема": "subject", "objet": "subject",
		"to": "to", "an": "to", "кому": "to", "cc": "to", "kopie": "to", "à": "to", "reply-to": "to", "antwort an": "to",
	}
	if got := forwardKeys; len(got) != len(want) {
		t.Errorf("forward keys %v", got)
	}
	for k, v := range want {
		if forwardKeys[k] != v {
			t.Errorf("forward key %q = %q, want %q", k, forwardKeys[k], v)
		}
	}
	if len(monthNames) != 77 || monthNames["jänner"] != time.January || monthNames["нояб"] != time.November || monthNames["mrz"] != time.March {
		t.Errorf("%d month names", len(monthNames))
	}
	got := strings.Split(strings.Trim(monthName, "()"), "|")
	slices.Sort(got)
	wantNames := strings.Split("apr|april|aug|august|dec|december|dez|dezember|feb|february|februar|jaenner|jan|januar|january|"+
		"jul|juli|july|jun|june|juni|jänner|maerz|mai|mar|march|may|mrz|mär|märz|nov|november|oct|october|okt|oktober|"+
		"sep|sept|september", "|")
	slices.Sort(wantNames)
	if !slices.Equal(got, wantNames) {
		t.Errorf("named-date months\n%v\nwant\n%v", got, wantNames)
	}
	for _, s := range []string{"WG: x", "Fwd: x", "TR: x", "Пересл.: x", "[ext] Weitergeleitet: x"} {
		if !forwardSubject.MatchString(s) {
			t.Errorf("%q is a forward", s)
		}
	}
	for _, s := range []string{"-----Ursprüngliche Nachricht-----", "Begin forwarded message:", "-- mensaje reenviado --",
		"> Начало переадресованного сообщения:"} {
		if !forwardMarker.MatchString(s) {
			t.Errorf("%q is a forward marker", s)
		}
	}
	// A subset of the languages (a household's content languages) keeps only theirs.
	if got := langMail.forwardKeys([]string{"en"}); got["von"] != "" || got["from"] != "from" {
		t.Errorf("English only: %v", got)
	}
}

// TestLanguageCatalogueChecks: a broken language file is refused, naming the entry.
func TestLanguageCatalogueChecks(t *testing.T) {
	for name, tc := range map[string]struct{ file, yaml, want string }{
		"two kinds":  {"xx/mail/f.yaml", "catalog: mail.forward\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, marker: x, style: line, header: y, field: from}\n", "exactly one of"},
		"group":      {"xx/mail/f.yaml", "catalog: mail.forward\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, subject_prefix: (fwd)}\n", "capturing group"},
		"field":      {"xx/mail/f.yaml", "catalog: mail.forward\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, header: von, field: sender}\n", "field \"sender\""},
		"month":      {"xx/mail/m.yaml", "catalog: mail.months\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, month: 13, names: [x]}\n", "month 13"},
		"conflict":   {"xx/mail/m.yaml", "catalog: mail.months\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, month: 2, names: [mai]}\n", `month name "mai"`},
		"header two": {"xx/mail/f.yaml", "catalog: mail.forward\nschema: 1\nversion: 2026-12-26\nentries:\n  - {key: a, header: von, field: to}\n", `header "von"`},
	} {
		t.Run(name, func(t *testing.T) {
			fsys := mapFS(tc.file, tc.yaml)
			for _, p := range []string{"de/mail/months.yaml", "de/mail/forward.yaml"} {
				b, err := os.ReadFile("../../data/lang/" + p)
				if err != nil {
					t.Fatal(err)
				}
				fsys[p] = mapFile(string(b))
			}
			if _, err := loadLang(fsys); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func mapFS(name, data string) fstest.MapFS { return fstest.MapFS{name: mapFile(data)} }

func mapFile(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
