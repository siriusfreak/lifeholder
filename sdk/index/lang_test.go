package index

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func TestGuessLang(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"Sehr geehrte Damen und Herren, anbei erhalten Sie die Rechnung für den Monat Oktober.", LangDE},
		{"Ihre Bestellung wurde versandt und ist unterwegs.", LangDE},
		{"Grüße aus München", LangDE}, // umlauts alone
		{"Dear customer, your invoice for October is attached. Thank you for your order.", LangEN},
		{"Здравствуйте! Ваш заказ отправлен, номер отслеживания ниже.", LangRU},
		{"Привет, посмотри Rechnung от Telekom", LangRU}, // mostly Cyrillic
		{"Telekom Mobilfunk 2025", LangSimple},           // no function words
		{"12345 67890", LangSimple},
		{"", LangSimple},
		{"Geachte klant, hierbij ontvangt u de factuur van oktober.", LangNL},
		{"Дякуємо за замовлення, посилка вже в дорозі.", LangUK},
		{"Заказ ждёт вас в пункте выдачи", LangRU}, // ё and ы: Russian
		{"Заказ отправлен", LangRU},                // no evidence either way: Cyrillic stays Russian
		{"die het", LangDE},               // a tie with Dutch keeps the settled answer
		{"het een van", LangNL},           // Dutch ahead of German and English
		{"Перевод з/п за ноябрь", LangRU}, // «з/п» is Russian, not the Ukrainian «з»
		{"Та же сумма", LangRU},           // «та» is a Russian word too
		{"Ви отримали лист", LangUK},      // «ви» and і: Ukrainian ahead
	} {
		t.Run(tc.text, func(t *testing.T) {
			if got := GuessLang(tc.text); got != tc.want {
				t.Fatalf("GuessLang = %q, want %q", got, tc.want)
			}
		})
	}
}

// corpus reads testdata/guesslang/<lang>.txt: one sample per paragraph.
func corpus(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob("testdata/guesslang/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("corpus: %v (%d files)", err, len(files))
	}
	out := map[string][]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lang := strings.TrimSuffix(filepath.Base(f), ".txt")
		for p := range strings.SplitSeq(string(b), "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				out[lang] = append(out[lang], p)
			}
		}
	}
	return out
}

// The close pairs of ADR 0009 §5: Dutch and German, Russian and Ukrainian. Each sample of the
// corpus says the same thing in each language of a pair, so a guess that only looks at the script
// or at shared words fails here.
func TestGuessLangCorpus(t *testing.T) {
	c := corpus(t)
	for _, lang := range []string{LangDE, LangNL, LangEN, LangRU, LangUK, LangSimple} {
		if len(c[lang]) < 5 {
			t.Fatalf("corpus %s: %d samples", lang, len(c[lang]))
		}
		for _, s := range c[lang] {
			if got := GuessLang(s); got != lang {
				t.Errorf("%s sample %q: GuessLang = %q", lang, s, got)
			}
		}
	}
}

// guessLangR1 is GuessLang as R1 shipped it (de, en, ru only).
func guessLangR1(text string) string {
	de := wordSetR1("der die das und ist nicht mit für von den dem ein eine einen zu im auf sie wir ihr ihre ihnen bitte sehr geehrte vielen dank rechnung betrag bei auch wird wurde haben sind oder als nach aus über")
	en := wordSetR1("the and is are not with for of to in on you we your our please dear thanks thank invoice amount at also will was have has or as after from about this that")
	var cyr, latin, umlauts int
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		case unicode.Is(unicode.Latin, r):
			latin++
			if strings.ContainsRune("äöüßÄÖÜ", r) {
				umlauts++
			}
		}
	}
	if cyr+latin < 3 {
		return LangSimple
	}
	if cyr*10 >= (cyr+latin)*3 {
		return LangRU
	}
	d, e := umlauts, 0
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if de[w] {
			d++
		}
		if en[w] {
			e++
		}
	}
	switch {
	case d == 0 && e == 0:
		return LangSimple
	case d > e:
		return LangDE
	case e > d:
		return LangEN
	}
	return LangSimple
}

func wordSetR1(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// The household's own records keep their language: every German, English, Russian and
// unguessable sample (and mixes of them) gets the answer R1 gave, so re-indexing after the
// upgrade moves no passage to another stemmer. Only Dutch and Ukrainian text changes.
func TestGuessLangKeepsR1Answers(t *testing.T) {
	c := corpus(t)
	var samples []string
	for _, lang := range []string{LangDE, LangEN, LangRU, LangSimple} {
		samples = append(samples, c[lang]...)
	}
	for i := range c[LangDE] {
		samples = append(samples, c[LangDE][i]+" "+c[LangEN][i], c[LangRU][i]+" "+c[LangDE][i], c[LangEN][i]+" "+c[LangRU][i])
	}
	samples = append(samples, "Rechnung Nr. 4711 vom 03.05.", "Paket DHL 00340434161094000501", "Re: Termin", "Ihre Fahrkarte / your ticket",
		"Abbuchung SEPA-Lastschrift Stadtwerke", "Перевод на карту Sparkasse", "Amazon.de Bestellung",
		// Bookings and notes with a token that is also a Dutch word: a tie keeps R1's answer.
		"OP Rechnung", "Rechnung TE-123", "DIN EN ISO 9001 Rechnung", "Paket zugestellt worden", "Miete van der Berg",
		"Gutschrift van den Berg Miete", "Rechnung Kunden-Nr. EN-4711", "Zahlung OP 4711 Rechnung", "the van", "invoice op 12",
		"We met the deadline", "Die Zahlung ist bezahlt worden",
		// Russian with «з/п» or «та», which Ukrainian also writes.
		"з/п за ноябрь", "Перевод з/п", "Аванс з/п декабрь", "Та же сумма", "та самая квитанция")
	for _, s := range samples {
		if got, want := GuessLang(s), guessLangR1(s); got != want {
			t.Errorf("%q: GuessLang = %q, R1 said %q", s, got, want)
		}
	}
}

// A function word belongs to one guessed language of its script: otherwise a text of one would
// score for the other, and adding a language would move texts it never wrote.
func TestGuessedWordsAreDistinct(t *testing.T) {
	seen := map[string]string{}
	for _, l := range languages {
		if l.Script == nil {
			if l.Words != "" || l.Letters != "" {
				t.Errorf("%s lists words or letters but no script", l.Code)
			}
			continue
		}
		for _, w := range strings.Fields(l.Words) {
			key := scriptName(l.Script) + ":" + w
			if prev, ok := seen[key]; ok {
				t.Errorf("word %q is in %s and %s", w, prev, l.Code)
			}
			seen[key] = l.Code
		}
		for _, r := range l.Letters {
			if !unicode.Is(l.Script, r) {
				t.Errorf("%s: letter %q is not of its script", l.Code, r)
			}
			key := "letter:" + string(r)
			if prev, ok := seen[key]; ok {
				t.Errorf("letter %q is in %s and %s", r, prev, l.Code)
			}
			seen[key] = l.Code
		}
	}
}

func scriptName(r *unicode.RangeTable) string {
	for name, t := range unicode.Scripts {
		if t == r {
			return name
		}
	}
	return "?"
}

func TestFTSConfig(t *testing.T) {
	for lang, want := range map[string]string{LangDE: "german", LangRU: "russian", LangEN: "english", LangSimple: "simple",
		"fr": "french", LangNL: "dutch", "et": "estonian", LangUK: "simple", "xx": "simple", "": "simple", "german": "simple"} {
		if got := FTSConfig(lang); got != want {
			t.Errorf("FTSConfig(%q) = %q, want %q", lang, got, want)
		}
	}
}

func TestChunkLang(t *testing.T) {
	for lang, want := range map[string]string{LangDE: LangDE, LangNL: LangNL, LangUK: LangSimple, "xx": LangSimple,
		LangSimple: LangSimple, "": LangSimple} {
		if got := ChunkLang(lang); got != want {
			t.Errorf("ChunkLang(%q) = %q, want %q", lang, got, want)
		}
	}
	// Whatever GuessLang answers can be stored.
	for _, samples := range corpus(t) {
		for _, s := range samples {
			if l := ChunkLang(GuessLang(s)); l != LangSimple && FTSConfig(l) == "simple" {
				t.Errorf("%q stores %q without a configuration", s, l)
			}
		}
	}
}

func TestConfigs(t *testing.T) {
	// The default languages give today's OR: german, russian, english, whatever their order.
	for _, langs := range [][]string{DefaultLanguages, {LangRU, LangEN, LangDE}, {LangEN, LangDE, LangRU, LangDE}} {
		if got := Configs(langs); !slices.Equal(got, []string{"german", "russian", "english"}) {
			t.Errorf("Configs(%v) = %v", langs, got)
		}
	}
	if got := Configs([]string{LangNL, LangUK, "xx", LangEN, LangSimple}); !slices.Equal(got, []string{"english", "dutch"}) {
		t.Errorf("Configs(nl, uk, xx, en) = %v", got)
	}
	if got := Configs(nil); len(got) != 0 {
		t.Errorf("Configs(nil) = %v", got)
	}
}

func TestNormalizeLanguages(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{
		{nil, DefaultLanguages},
		{[]string{"", " ", "x", "toolong"}, DefaultLanguages},
		{[]string{"nl-BE", "NL", "de", " en "}, []string{"nl", "de", "en"}},
		{[]string{"ru", "uk"}, []string{"ru", "uk"}},
		{[]string{"a1", "fil"}, []string{"fil"}},
		{[]string{"de", "en", "ru", "nl", "fr", "es", "it", "pt", "da", "sv"}, []string{"de", "en", "ru", "nl", "fr", "es", "it", "pt"}},
	} {
		if got := NormalizeLanguages(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("NormalizeLanguages(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// The default is a copy: a caller appending to it changes nothing here.
	got := NormalizeLanguages(nil)
	got[0] = "xx"
	if DefaultLanguages[0] != LangDE {
		t.Fatal("NormalizeLanguages handed out DefaultLanguages itself")
	}
}

func TestLanguageTable(t *testing.T) {
	seen := map[string]bool{}
	configs := map[string]bool{}
	for i, l := range languages {
		if !langCode.MatchString(l.Code) || seen[l.Code] {
			t.Errorf("row %d: code %q malformed or repeated", i, l.Code)
		}
		seen[l.Code] = true
		if l.Name == "" {
			t.Errorf("%s has no name", l.Code)
		}
		if l.Config != "" {
			if configs[l.Config] || l.Config == "simple" {
				t.Errorf("%s: configuration %q repeated or simple", l.Code, l.Config)
			}
			configs[l.Config] = true
		}
		if got, ok := Lookup(l.Code); !ok || got.Code != l.Code || Name(l.Code) != l.Name {
			t.Errorf("Lookup(%s) = %+v %v", l.Code, got, ok)
		}
	}
	if !slices.Equal([]string{languages[0].Code, languages[1].Code, languages[2].Code}, []string{LangDE, LangRU, LangEN}) {
		t.Error("the table must start with de, ru, en (the order lexical search ORs them in)")
	}
	if Name("xx") != "xx" {
		t.Error("Name of an unknown code")
	}
}
