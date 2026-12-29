package tax

import (
	"embed"
	"fmt"
	"strings"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The tax texts as a keyed catalogue (ADR 0009 §2 step 2, the I4 sweep for tax): the en and ru
// texts stay where they are in Go, keyed maps of Variants (findingTexts and the maps the rule files
// copy into it at init, the to-dos of nkTaskTexts), of i18n.Text (paramPhrases, the catalogue
// labels of catalogueTexts) and the plain texts of localTexts; other locales are overlay files,
// locales/<locale>.yaml, keyed by
//
//	finding.<finding key>.title, finding.<finding key>.detail  (catalogueKey: "r001.voluntary")
//	nk_task.<kind>.title, nk_task.<kind>.detail
//	phrase.<param>.<value>                                       (the "" value is phrase.<param>.default)
//	label.<catalogue key>                                        (texts only; terms stay German)
//	text.<key>                                                   (localTexts)
//
// The catalogue is registered as unit "tax" the first time a text is rendered, after every init
// has filled the maps, and its overlays are laid back into them, so each Pick finds the locale. A
// text an overlay leaves out reads English (the field falls back, not the whole text). The overlay
// gate of the keyed catalogues (internal/archtest) reads texts_i18n.go files only; the tax overlay
// has its own test (texts_catalogue_i18n_test.go) with the same rules.

//go:embed locales
var overlayFiles embed.FS

var (
	overlayOnce  sync.Once
	taxCatalogue *i18n.Catalogue
)

// localized registers the catalogue and lays its overlays into the maps, once.
func localized() {
	overlayOnce.Do(func() {
		msgs, set := catalogueMessages()
		taxCatalogue = i18n.Register("tax", msgs).WithOverlays(overlayFiles, "locales")
		for key, apply := range set {
			for loc, s := range taxCatalogue.Message(key) {
				if loc == i18n.EN || loc == i18n.RU {
					continue
				}
				apply(loc, s)
			}
		}
	})
}

// catalogueMessages are the tax texts by catalogue key, and per key how a text of another locale
// goes back into its map.
func catalogueMessages() (i18n.Messages, map[string]func(i18n.Locale, string)) {
	msgs := i18n.Messages{}
	set := map[string]func(i18n.Locale, string){}
	add := func(key string, t i18n.Text, apply func(i18n.Locale, string)) {
		if t[i18n.EN] == "" {
			return
		}
		if _, dup := msgs[key]; dup {
			panic(fmt.Sprintf("tax: catalogue key %q twice", key))
		}
		msgs[key] = pair(t[i18n.EN], t[i18n.RU])
		set[key] = apply
	}
	variants := func(prefix string, m map[string]texts) {
		for k, v := range m {
			v := v
			base := prefix + "." + catalogueKey(k)
			add(base+".title", pair(v[i18n.EN].Title, v[i18n.RU].Title), func(loc i18n.Locale, s string) {
				t, ok := v[loc]
				if !ok {
					t = v[i18n.EN]
				}
				t.Title = s
				v[loc] = t
			})
			add(base+".detail", pair(v[i18n.EN].Detail, v[i18n.RU].Detail), func(loc i18n.Locale, s string) {
				t, ok := v[loc]
				if !ok {
					t = v[i18n.EN]
				}
				t.Detail = s
				v[loc] = t
			})
		}
	}
	text := func(key string, t i18n.Text) {
		add(key, t, func(loc i18n.Locale, s string) { t[loc] = s })
	}
	variants("finding", findingTexts)
	variants("nk_task", nkTaskTexts)
	for param, opts := range paramPhrases {
		for value, t := range opts {
			if value == "" {
				value = "default"
			}
			text("phrase."+catalogueKey(param)+"."+catalogueKey(value), t)
		}
	}
	for k, l := range catalogueTexts {
		if !l.isTerm() {
			text("label."+catalogueKey(k), l.text)
		}
	}
	for k, t := range localTexts {
		text("text."+k, t)
	}
	return msgs, set
}

// pair is a message of an English and a Russian text (none when ru is empty). It is built, not
// written as a literal: the texts are the maps' own, which the server texts inventory reads there.
func pair(en, ru string) i18n.Text {
	t := make(i18n.Text, 2)
	t[i18n.EN] = en
	if ru != "" {
		t[i18n.RU] = ru
	}
	return t
}

// catalogueKey is a map key as a catalogue key: lower case, other characters than [a-z0-9_.-] as
// "_" ("R001.voluntary" is "r001.voluntary", "core:params_provisional" "core_params_provisional").
func catalogueKey(k string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			return r
		}
		return '_'
	}, k)
}

// say is the localTexts text key in loc, formatted with args (fmt verbs, the same in every locale).
func say(loc Locale, key string, args ...any) string {
	localized()
	t, ok := localTexts[key]
	if !ok {
		panic("tax: no text " + key)
	}
	return fmt.Sprintf(t.Pick(i18n.Locale(loc)), args...)
}

// localTexts are the texts that were per-locale branches of the code (to-dos, letter
// explanations): en and ru as they were, other locales in the overlay (text.<key>).
var localTexts = map[string]i18n.Text{
	"einspruch_task.title": {
		i18n.RU: "Подать Einspruch на Steuerbescheid %d до %s",
		i18n.EN: "File an Einspruch against the Steuerbescheid %d by %s"},
	"einspruch_task.intro": {
		i18n.RU: "Bescheid расходится с декларацией. Проверьте черновик, дополните имена и подпишите (при совместной оценке — оба). Черновик:\n\n",
		i18n.EN: "The Bescheid departs from the return. Check the draft, fill in the names and sign (both spouses for a joint assessment). Draft:\n\n"},
	"unterhalt_task.title": {
		i18n.RU: "Unterhalt %s: %s",
		i18n.EN: "Unterhalt %s: %s"},
	"unterhalt_task.notes": {
		i18n.RU: "Unterhalt §33a, %s. Отметьте в «Налоги → Unterhalt», когда готово.",
		i18n.EN: "Unterhalt §33a, %s. Tick it under Tax → Unterhalt when done."},
	"unterhalt_check.erklaerung": {
		i18n.RU: "двуязычная Unterhaltserklärung, подтверждённая Heimatbehörde (на каждого человека)",
		i18n.EN: "bilingual Unterhaltserklärung confirmed by the Heimatbehörde (one per person)"},
	"unterhalt_check.proof": {
		i18n.RU: "выписки/Buchungsbestätigungen с получателем — переводы только на его счёт",
		i18n.EN: "bank statements naming the recipient — transfers to the recipient's own account only"},
	"unterhalt_check.beduerftig": {
		i18n.RU: "доказательства Bedürftigkeit: доходы (Rentenbescheid и т. п.) и имущество ≤ 15 500 € с переводом на немецкий",
		i18n.EN: "proof of need: income (Rentenbescheid etc.) and assets ≤ €15,500, with a German translation"},
	"unterhalt_check.erwerb": {
		i18n.RU: "справка врача или иной документ, почему получатель не может работать (Erwerbsobliegenheit)",
		i18n.EN: "a doctor's certificate or other proof why the recipient cannot work (Erwerbsobliegenheit)"},
	"donation_task.title": {
		i18n.RU: "Запросить Zuwendungsbestätigung: %s (%s)",
		i18n.EN: "Request the Zuwendungsbestätigung: %s (%s)"},
	"nk_letter.explanation": {
		i18n.RU: "Письмо арендодателю на немецком: просьба выдать Bescheinigung nach §35a EStG к расчёту за %s — суммы haushaltsnahe Dienstleistungen и Handwerkerleistungen с долей работ и вашей долей. Без неё долю работ указать нельзя (BMF 09.11.2016 Rn. 40). Арендодатель обязан её выдать; право квартиросъёмщика на вычет — BFH VI R 24/20. Подпишите, добавьте адрес и отправьте письмом или e-mail.",
		i18n.EN: "A letter to the landlord in German asking for a Bescheinigung nach §35a EStG for the %s statement: the haushaltsnahe Dienstleistungen and Handwerkerleistungen with their labour share and your share. Without it the labour share cannot be claimed (BMF 09.11.2016 Rn. 40); the tenant's right to the credit is BFH VI R 24/20. Sign it, add your address and send it by post or e-mail."},
	"elster_task.title": {
		i18n.RU: "ELSTER: скачать Steuerbescheid%s и загрузить в «Документы»",
		i18n.EN: "ELSTER: download the Steuerbescheid%s and add it to Documents"},
	"elster_task.notes": {
		i18n.RU: "Finanzamt выложил Bescheid в ваш ELSTER-Postfach. Он считается полученным %s (§122a Abs. 4 AO), даже если вы его не открыли; Einspruch можно подать до %s (§355 AO). Скачайте PDF в Mein ELSTER → Posteingang и загрузите в «Документы»: проверка Bescheid («Налоги → Bescheid») сравнит его с декларацией и закроет эту задачу.",
		i18n.EN: "The Finanzamt made a Bescheid available in your ELSTER postbox. It counts as received on %s (§122a Abs. 4 AO), whether or not you open it; the Einspruch deadline is %s (§355 AO). Download the PDF in Mein ELSTER → Posteingang and upload it to Documents: the Bescheid check (Tax → Bescheid) compares it with your return and closes this to-do."},
}
