package share

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The share page and the default titles as they were before the page catalogue (ADR 0009 §2):
// moving them into i18n changes no text in any language.

var oldPageTexts = map[string]pageTexts{
	"de": {Lang: "de", For: "Für", ValidUntil: "Gültig bis", Files: "Dokumente", Download: "Herunterladen",
		DownloadAll: "Alle als ZIP herunterladen", Empty: "Zurzeit sind keine Dokumente verfügbar.",
		PINTitle: "PIN erforderlich", PINLabel: "PIN oder Passwort", PINSubmit: "Öffnen",
		PINWrong:   "Die PIN ist falsch. Nach zu vielen Fehlversuchen wird der Link gesperrt.",
		EndedTitle: "Link nicht mehr gültig",
		EndedText:  "Dieser Link ist abgelaufen oder wurde zurückgezogen. Bitte wenden Sie sich an die Person, die ihn Ihnen geschickt hat.",
		Privacy: "Nur zur Ansicht für den genannten Empfänger. Jeder Abruf wird protokolliert (Zeitpunkt und " +
			"gekürzte IP-Adresse). Bitte nicht weitergeben.",
		NotFoundTitle: "Link nicht gefunden", NotFoundText: "Dieser Link ist ungültig.",
		Watermark: "PDF-Dateien und Scans tragen den Vermerk „Nur für …“.",
		ZipTooBig: "Zu groß für ein ZIP-Archiv. Bitte laden Sie die Dokumente einzeln herunter.",
		Busy:      "Gerade werden andere Downloads vorbereitet. Bitte versuchen Sie es in einer Minute erneut."},
	"en": {Lang: "en", For: "For", ValidUntil: "Valid until", Files: "Documents", Download: "Download",
		DownloadAll: "Download all as ZIP", Empty: "No documents are available right now.",
		PINTitle: "PIN required", PINLabel: "PIN or password", PINSubmit: "Open",
		PINWrong:   "Wrong PIN. Too many wrong attempts lock the link.",
		EndedTitle: "Link no longer valid",
		EndedText:  "This link has expired or was withdrawn. Please ask the person who sent it to you.",
		Privacy: "For the named recipient only. Every access is logged (time and shortened IP address). " +
			"Please do not pass it on.",
		NotFoundTitle: "Link not found", NotFoundText: "This link is not valid.",
		Watermark: "PDF files and scans are stamped „Nur für …“ (for the recipient only).",
		ZipTooBig: "Too big for one ZIP archive. Please download the documents one by one.",
		Busy:      "Other downloads are being prepared right now. Please try again in a minute."},
	"ru": {Lang: "ru", For: "Для", ValidUntil: "Действует до", Files: "Документы", Download: "Скачать",
		DownloadAll: "Скачать всё (ZIP)", Empty: "Сейчас документов нет.",
		PINTitle: "Нужен PIN", PINLabel: "PIN или пароль", PINSubmit: "Открыть",
		PINWrong:   "Неверный PIN. После нескольких ошибок ссылка блокируется.",
		EndedTitle: "Ссылка больше не действует",
		EndedText:  "Срок ссылки истёк или её отозвали. Обратитесь к человеку, который её прислал.",
		Privacy: "Только для указанного получателя. Каждый доступ записывается (время и сокращённый IP-адрес). " +
			"Пожалуйста, не пересылайте.",
		NotFoundTitle: "Ссылка не найдена", NotFoundText: "Эта ссылка недействительна.",
		Watermark: "На PDF и сканах стоит отметка «Nur für …» (только для получателя).",
		ZipTooBig: "Слишком много для одного ZIP. Скачайте документы по одному.",
		Busy:      "Сейчас готовятся другие загрузки. Попробуйте ещё раз через минуту."},
}

// oldTitles are the default titles before the catalogue: de, en, ru.
var oldTitles = map[string][3]string{
	PurposeFlat:     {"Unterlagen für die Wohnungsbewerbung", "Documents for the flat application", "Документы для заявки на квартиру"},
	PurposeTax:      {"Unterlagen für die Steuererklärung", "Documents for the tax return", "Документы для налоговой декларации"},
	PurposeInsurer:  {"Unterlagen für die Versicherung", "Documents for the insurer", "Документы для страховой"},
	PurposeAuthorit: {"Unterlagen für die Behörde", "Documents for the authority", "Документы для ведомства"},
	PurposeOther:    {"Freigegebene Unterlagen", "Shared documents", "Документы"},
}

func TestPageTextsUnchanged(t *testing.T) {
	for _, lang := range []string{"de", "en", "ru", "", "fr", "ru-RU"} {
		want, ok := oldPageTexts[lang]
		if !ok {
			want = oldPageTexts["de"]
		}
		if got := textsFor(lang); got != want {
			t.Errorf("textsFor(%q) =\n%+v\nwant\n%+v", lang, got, want)
		}
	}
	for purpose, want := range oldTitles {
		for i, lang := range []string{"de", "en", "ru"} {
			if got := defaultTitle(purpose, lang); got != want[i] {
				t.Errorf("defaultTitle(%s, %s) = %q, want %q", purpose, lang, got, want[i])
			}
		}
		if got := defaultTitle(purpose, ""); got != want[0] {
			t.Errorf("defaultTitle(%s, \"\") = %q", purpose, got)
		}
	}
	if got := defaultTitle("spam", "de"); got != "" {
		t.Errorf("unknown purpose = %q", got)
	}
}

func TestEndedTextsUnchanged(t *testing.T) {
	b := Bundle{ID: uuid.Nil, Title: "Mietunterlagen", Recipient: "Hausverwaltung", Views: 3, Downloads: 2}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		locale, reason, title, notes string
	}{
		{"ru", ReasonLocked, "Ссылка для «Hausverwaltung» заблокирована: 10 неверных PIN",
			"Lifeholder закрыл ссылку «Mietunterlagen» 25.12.2026: PIN ввели неверно 10 раз. Если получателю ещё нужны документы, " +
				"сделайте новую ссылку с новым PIN; журнал доступа — в разделе «Поделиться»."},
		{"en", ReasonLocked, "Share link for «Hausverwaltung» locked after 10 wrong PINs",
			"Lifeholder closed the link «Mietunterlagen» on 25.12.2026: someone typed a wrong PIN 10 times. Make a new link with a " +
				"new PIN if the recipient still needs the documents; see the access log under «Share»."},
		{"ru", ReasonExpired, "Ссылка для «Hausverwaltung» истекла",
			"Lifeholder закрыл ссылку «Mietunterlagen» 25.12.2026. Открытий: 3, скачиваний: 2. Если ещё нужно — сделайте новую " +
				"ссылку в разделе «Поделиться»."},
		{"de", ReasonExpired, "Freigabelink für «Hausverwaltung» abgelaufen",
			"Lifeholder hat den Link «Mietunterlagen» am 25.12.2026 geschlossen. 3-mal geöffnet, 2 Downloads. Wird er noch " +
				"gebraucht, erstellen Sie unter «Teilen» einen neuen Link."},
		{"nl", ReasonExpired, "Share link for «Hausverwaltung» expired",
			"Lifeholder closed the link «Mietunterlagen» on 25.12.2026. Opened 3 times, 2 downloads. Make a new link under «Share» " +
				"if it is still needed."},
	} {
		title, notes := endedTexts(c.locale, b, c.reason, now)
		if title != c.title || notes != c.notes {
			t.Errorf("%s %s:\n%q\n%q", c.locale, c.reason, title, notes)
		}
	}
}

func TestLangs(t *testing.T) {
	if !slices.Equal(Langs, []string{"de", "en", "ru"}) {
		t.Errorf("Langs = %v", Langs)
	}
	for in, want := range map[string]string{"": "de", "de": "de", "EN": "en", "ru": "ru"} {
		if got, err := ParseLang(in); err != nil || got != want {
			t.Errorf("ParseLang(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"fr", "nl", "de-AT", "deutsch"} {
		if _, err := ParseLang(in); err == nil {
			t.Errorf("ParseLang(%q) accepted", in)
		}
	}
	// The page catalogue is a document catalogue: its German is the recipient's, not a UI locale's
	// (de is one since I4 through the units' interface catalogues).
	if c, ok := i18n.Default().Catalogue("share"); !ok || c.Kind() != i18n.Document {
		t.Errorf("share catalogue %v %v", ok, i18n.Default().Locales())
	}
	// A request's tag wins over the deprecated enum; both given must agree.
	de, en, ru := "de", "en", "ru"
	for _, c := range []struct {
		r    bundleRequest
		want string
		ok   bool
	}{
		{bundleRequest{LangTag: &en}, "en", true},
		{bundleRequest{Lang: &ru}, "ru", true},
		{bundleRequest{Lang: &ru, LangTag: &ru}, "ru", true},
		{bundleRequest{Lang: &de, LangTag: &en}, "", false},
		{bundleRequest{}, "de", true},
	} {
		c.r.Recipient, c.r.Purpose, c.r.Documents = "x", PurposeOther, []uuid.UUID{uuid.Nil}
		in := c.r.input()
		err := in.normalize()
		if (err == nil) != c.ok || (c.ok && in.Lang != c.want) {
			t.Errorf("%+v: %q %v", c.r, in.Lang, err)
		}
	}
}
