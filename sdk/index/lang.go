package index

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// The language table of full-text search (ADR 0009 §5). One table answers three questions:
//
//   - which Postgres text search configuration a language's passages are stemmed in (FTSConfig;
//     the SQL side is lh_fts_config in migration 20270204070000_search_fts_config.sql, and
//     TestLanguagesMatchPostgres holds the two to each other and to pg_ts_config);
//   - which language a text is written in (GuessLang, from the letters and function words of the
//     languages that list them);
//   - what to call a language in a prompt (Name).
//
// Every built-in Snowball configuration of Postgres 18 has a code here, so a new search language
// is a registry entry, never a schema change. A code's configuration never changes once
// passages may carry it: stored vectors are not recomputed (lh_fts_config is IMMUTABLE). A
// language without a configuration (Ukrainian) is indexed unstemmed and stored as LangSimple,
// so mapping it later is safe.

// Language codes the code base names; every other code is a row of the table.
const (
	LangDE     = "de"
	LangRU     = "ru"
	LangEN     = "en"
	LangNL     = "nl"
	LangUK     = "uk"
	LangSimple = "simple" // unknown language, or one without a configuration: indexed unstemmed
)

// Language is one row of the table.
type Language struct {
	// Code is the BCP 47 primary language subtag: what chunks.lang stores ("de").
	Code string
	// Config is the Postgres text search configuration ("german"); empty when Postgres has none,
	// and then the language is indexed and searched unstemmed ('simple').
	Config string
	// Name is the English name, for prompts.
	Name string
	// Script is the writing system GuessLang counts the language's letters in (unicode.Latin,
	// unicode.Cyrillic); nil = not guessed.
	Script *unicode.RangeTable
	// Letters are letters of its script that point to it (German umlauts, Russian ы); each
	// occurrence counts once.
	Letters string
	// Words are frequent function words (lower case, space-separated); each occurrence counts once.
	// They are chosen not to be words, or common abbreviations, of the other guessed languages of
	// the script (Russian «та», «з/п»; German "worden"), so adding a language does not move a text
	// of another.
	Words string
	// Settled marks the languages GuessLang told apart from the start (German, English, Russian):
	// among them the evidence decides as it always did. A language guessed later takes a text only
	// with more evidence than every other language of its script; a tie keeps the settled answer.
	Settled bool
}

// languages is the table. The first three keep today's order (it is the order of the OR in a
// lexical query); the rest are sorted by code.
var languages = []Language{
	{Code: LangDE, Config: "german", Name: "German", Script: unicode.Latin, Letters: "äöüßÄÖÜ", Settled: true,
		Words: "der die das und ist nicht mit für von den dem ein eine einen zu im auf sie wir ihr ihre ihnen bitte sehr geehrte vielen dank rechnung betrag bei auch wird wurde haben sind oder als nach aus über"},
	{Code: LangRU, Config: "russian", Name: "Russian", Script: unicode.Cyrillic, Letters: "ыэъёЫЭЪЁ", Settled: true,
		Words: "и что это как от или но мы вы с из был была были"},
	{Code: LangEN, Config: "english", Name: "English", Script: unicode.Latin, Settled: true,
		Words: "the and is are not with for of to in on you we your our please dear thanks thank invoice amount at also will was have has or as after from about this that"},
	{Code: "ar", Config: "arabic", Name: "Arabic"},
	{Code: "ca", Config: "catalan", Name: "Catalan"},
	{Code: "da", Config: "danish", Name: "Danish"},
	{Code: "el", Config: "greek", Name: "Greek"},
	{Code: "es", Config: "spanish", Name: "Spanish"},
	{Code: "et", Config: "estonian", Name: "Estonian"},
	{Code: "eu", Config: "basque", Name: "Basque"},
	{Code: "fi", Config: "finnish", Name: "Finnish"},
	{Code: "fr", Config: "french", Name: "French"},
	{Code: "ga", Config: "irish", Name: "Irish"},
	{Code: "hi", Config: "hindi", Name: "Hindi"},
	{Code: "hu", Config: "hungarian", Name: "Hungarian"},
	{Code: "hy", Config: "armenian", Name: "Armenian"},
	{Code: "id", Config: "indonesian", Name: "Indonesian"},
	{Code: "it", Config: "italian", Name: "Italian"},
	{Code: "lt", Config: "lithuanian", Name: "Lithuanian"},
	{Code: "nb", Config: "norwegian", Name: "Norwegian Bokmål"},
	{Code: "ne", Config: "nepali", Name: "Nepali"},
	{Code: LangNL, Config: "dutch", Name: "Dutch", Script: unicode.Latin,
		Words: "het een van en niet met voor op te dat zijn wij uw ons onze geachte bedankt factuur bedrag rekening betaling bij ook wordt werd hebben heeft naar deze dit uit nog maar graag"},
	{Code: "pt", Config: "portuguese", Name: "Portuguese"},
	{Code: "ro", Config: "romanian", Name: "Romanian"},
	{Code: "sr", Config: "serbian", Name: "Serbian"},
	{Code: "sv", Config: "swedish", Name: "Swedish"},
	{Code: "ta", Config: "tamil", Name: "Tamil"},
	{Code: "tr", Config: "turkish", Name: "Turkish"},
	{Code: LangUK, Name: "Ukrainian", Script: unicode.Cyrillic, Letters: "іїєґІЇЄҐ",
		Words: "і що це як від або але ми ви був була були"},
	{Code: "yi", Config: "yiddish", Name: "Yiddish"},
}

var (
	byCode = func() map[string]*Language {
		m := make(map[string]*Language, len(languages))
		for i := range languages {
			m[languages[i].Code] = &languages[i]
		}
		return m
	}()
	byConfig = func() map[string]string {
		m := map[string]string{}
		for _, l := range languages {
			if l.Config != "" {
				m[l.Config] = l.Code
			}
		}
		return m
	}()
	order = func() map[string]int {
		m := make(map[string]int, len(languages))
		for i, l := range languages {
			m[l.Code] = i
		}
		return m
	}()
	// guessed are the languages GuessLang chooses among, with their words as sets.
	guessed = func() []guess {
		var out []guess
		for _, l := range languages {
			if l.Script == nil {
				continue
			}
			g := guess{code: l.Code, script: l.Script, letters: l.Letters, settled: l.Settled, words: map[string]bool{}}
			for _, w := range strings.Fields(l.Words) {
				g.words[w] = true
			}
			out = append(out, g)
		}
		return out
	}()
)

type guess struct {
	code    string
	script  *unicode.RangeTable
	letters string
	settled bool
	words   map[string]bool
}

// Languages returns the table, in its order.
func Languages() []Language { return slices.Clone(languages) }

// Lookup returns the row of code.
func Lookup(code string) (Language, bool) {
	if l, ok := byCode[code]; ok {
		return *l, true
	}
	return Language{}, false
}

// FTSConfig maps a language code to its Postgres text search configuration; "simple" for a code
// without one (and for LangSimple). The answer is always a name of the table, safe to write into
// SQL text.
func FTSConfig(lang string) string {
	if l, ok := byCode[lang]; ok && l.Config != "" {
		return l.Config
	}
	return "simple"
}

// KnownConfig reports whether name is the configuration of a row of the table ("simple" is not):
// callers that write a configuration into SQL text check it first.
func KnownConfig(name string) bool {
	_, ok := byConfig[name]
	return ok
}

// ChunkLang is what a chunk of a text in lang stores in chunks.lang: the code itself when it has a
// configuration, else LangSimple. A code without a configuration is never stored, so giving it
// one later never leaves stale vectors behind.
func ChunkLang(lang string) string {
	if l, ok := byCode[lang]; ok && l.Config != "" {
		return l.Code
	}
	return LangSimple
}

// Configs returns the text search configurations of langs, without duplicates and without
// "simple", in the table's order (German, Russian and English first, as lexical search always
// ORed them).
func Configs(langs []string) []string {
	var codes []string
	for _, c := range langs {
		if l, ok := byCode[c]; ok && l.Config != "" && !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	slices.SortFunc(codes, func(a, b string) int { return order[a] - order[b] })
	out := make([]string, len(codes))
	for i, c := range codes {
		out[i] = byCode[c].Config
	}
	return out
}

// DefaultLanguages are the content languages of a household that has not set its own (ADR 0009
// §1): German, English and Russian, which search always covered.
var DefaultLanguages = []string{LangDE, LangEN, LangRU}

// MaxContentLanguages bounds how many content languages a search uses (each one is another
// stemmed alternative per word and another keyword list in the expansion).
const MaxContentLanguages = 8

var langCode = regexp.MustCompile(`^[a-z]{2,3}$`)

// NormalizeLanguages turns a household's content languages into the codes search uses: the
// primary subtag of each BCP 47 tag, lower case ("nl-BE" → "nl"), without duplicates, in the given
// order, at most MaxContentLanguages. Malformed entries are dropped; none left gives
// DefaultLanguages.
func NormalizeLanguages(tags []string) []string {
	var out []string
	for _, t := range tags {
		code, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(t)), "-")
		if !langCode.MatchString(code) || slices.Contains(out, code) {
			continue
		}
		out = append(out, code)
		if len(out) == MaxContentLanguages {
			break
		}
	}
	if len(out) == 0 {
		return slices.Clone(DefaultLanguages)
	}
	return out
}

// Name returns the English name of a language code, or the code itself when the table has no row.
func Name(code string) string {
	if l, ok := byCode[code]; ok {
		return l.Name
	}
	return code
}

// GuessLang names the language a text is written in, among the languages of the table that list
// letters or function words (German, English, Dutch; Russian, Ukrainian), or LangSimple when the
// evidence is too thin. The script decides first (at least 30 % Cyrillic letters is Cyrillic).
// Then the settled languages of the script answer as they always did: Cyrillic text is Russian;
// Latin text is German or English by the most letters and function words, LangSimple on a tie or
// without any. A language guessed later (Dutch, Ukrainian) replaces that answer only when it has
// more evidence than every other language of the script, so a German booking with a stray "OP"
// or "EN" and a Russian «з/п» keep R1's answer. The answer may be a code without a configuration
// (LangUK): ChunkLang says what to store.
func GuessLang(text string) string {
	var cyr, latin int
	score := make([]int, len(guessed))
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		case unicode.Is(unicode.Latin, r):
			latin++
		default:
			continue
		}
		for i, g := range guessed {
			if g.letters != "" && strings.ContainsRune(g.letters, r) {
				score[i]++
			}
		}
	}
	if cyr+latin < 3 {
		return LangSimple
	}
	script := unicode.Latin
	if cyr*10 >= (cyr+latin)*3 { // at least 30% Cyrillic letters
		script = unicode.Cyrillic
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
		for i, g := range guessed {
			if g.script == script && g.words[w] {
				score[i]++
			}
		}
	}
	// The settled answer: the script's only settled language whatever the evidence (Cyrillic was
	// always Russian), else the one with the most evidence, none on a tie.
	var settled []int
	for i, g := range guessed {
		if g.script == script && g.settled {
			settled = append(settled, i)
		}
	}
	answer := LangSimple
	switch {
	case len(settled) == 1:
		answer = guessed[settled[0]].code
	case len(settled) > 1:
		if i, ok := strictBest(score, settled); ok {
			answer = guessed[i].code
		}
	}
	// A later language takes the text only when it is ahead of every language of the script.
	var all []int
	for i, g := range guessed {
		if g.script == script {
			all = append(all, i)
		}
	}
	if i, ok := strictBest(score, all); ok && !guessed[i].settled {
		return guessed[i].code
	}
	return answer
}

// strictBest returns the index among idx with the highest positive score, if no other has it.
func strictBest(score []int, idx []int) (int, bool) {
	best, bestScore, tie := -1, 0, false
	for _, i := range idx {
		switch {
		case score[i] > bestScore:
			best, bestScore, tie = i, score[i], false
		case score[i] == bestScore && bestScore > 0:
			tie = true
		}
	}
	return best, best >= 0 && !tie
}
