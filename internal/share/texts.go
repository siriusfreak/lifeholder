package share

import (
	"fmt"
	"slices"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// endedTexts are the creator's to-do when a link ended by itself (§9.8: the creator's locale).
func endedTexts(locale string, b Bundle, reason string, now time.Time) (title, notes string) {
	day := now.Format("02.01.2006")
	loc := i18n.Locale(locale)
	if reason == ReasonLocked {
		return texts.Message("share_link_for_s_locked_after").Sprintf(b.Recipient, MaxPINFailures).Pick(loc), texts.Message("lifeholder_closed_the_link_s_on").Sprintf(b.Title, day, MaxPINFailures).Pick(loc)
	}
	return texts.Message("share_link_for_s_expired").Sprintf(b.Recipient).Pick(loc), texts.Message("lifeholder_closed_the_link_s_on_2").Sprintf(b.Title, day, b.Views, b.Downloads).Pick(loc)
}

// pageTexts are the recipient's page in the bundle's language.
type pageTexts struct {
	Lang, For, ValidUntil, Files, Download, DownloadAll, Empty, PINTitle, PINLabel, PINSubmit, PINWrong,
	EndedTitle, EndedText, Privacy, NotFoundTitle, NotFoundText, Watermark, ZipTooBig, Busy string
}

// DefaultLang is the language of a link that names none, and of the pages of a token that is not
// known: the recipient is a landlord, a Steuerberater or an insurer in Germany (the pack's legal
// language, ADR 0009 §1).
const DefaultLang = i18n.DE

// page is the share page's document catalogue: the recipient's page and the default titles. Its
// languages (Langs) are the languages a link may use; an overlay share/locales/<locale>.yaml adds
// one without touching Go (ADR 0009 §2).
var page = i18n.RegisterDocument("share", i18n.Messages{
	"page.for":          {i18n.DE: "Für", i18n.EN: "For", i18n.RU: "Для"},
	"page.valid_until":  {i18n.DE: "Gültig bis", i18n.EN: "Valid until", i18n.RU: "Действует до"},
	"page.files":        {i18n.DE: "Dokumente", i18n.EN: "Documents", i18n.RU: "Документы"},
	"page.download":     {i18n.DE: "Herunterladen", i18n.EN: "Download", i18n.RU: "Скачать"},
	"page.download_all": {i18n.DE: "Alle als ZIP herunterladen", i18n.EN: "Download all as ZIP", i18n.RU: "Скачать всё (ZIP)"},
	"page.empty": {i18n.DE: "Zurzeit sind keine Dokumente verfügbar.", i18n.EN: "No documents are available right now.",
		i18n.RU: "Сейчас документов нет."},
	"page.pin_title":  {i18n.DE: "PIN erforderlich", i18n.EN: "PIN required", i18n.RU: "Нужен PIN"},
	"page.pin_label":  {i18n.DE: "PIN oder Passwort", i18n.EN: "PIN or password", i18n.RU: "PIN или пароль"},
	"page.pin_submit": {i18n.DE: "Öffnen", i18n.EN: "Open", i18n.RU: "Открыть"},
	"page.pin_wrong": {i18n.DE: "Die PIN ist falsch. Nach zu vielen Fehlversuchen wird der Link gesperrt.",
		i18n.EN: "Wrong PIN. Too many wrong attempts lock the link.",
		i18n.RU: "Неверный PIN. После нескольких ошибок ссылка блокируется."},
	"page.ended_title": {i18n.DE: "Link nicht mehr gültig", i18n.EN: "Link no longer valid", i18n.RU: "Ссылка больше не действует"},
	"page.ended_text": {
		i18n.DE: "Dieser Link ist abgelaufen oder wurde zurückgezogen. Bitte wenden Sie sich an die Person, die ihn Ihnen geschickt hat.",
		i18n.EN: "This link has expired or was withdrawn. Please ask the person who sent it to you.",
		i18n.RU: "Срок ссылки истёк или её отозвали. Обратитесь к человеку, который её прислал."},
	"page.privacy": {
		i18n.DE: "Nur zur Ansicht für den genannten Empfänger. Jeder Abruf wird protokolliert (Zeitpunkt und " +
			"gekürzte IP-Adresse). Bitte nicht weitergeben.",
		i18n.EN: "For the named recipient only. Every access is logged (time and shortened IP address). " +
			"Please do not pass it on.",
		i18n.RU: "Только для указанного получателя. Каждый доступ записывается (время и сокращённый IP-адрес). " +
			"Пожалуйста, не пересылайте."},
	"page.not_found_title": {i18n.DE: "Link nicht gefunden", i18n.EN: "Link not found", i18n.RU: "Ссылка не найдена"},
	"page.not_found_text": {i18n.DE: "Dieser Link ist ungültig.", i18n.EN: "This link is not valid.",
		i18n.RU: "Эта ссылка недействительна."},
	"page.watermark": {i18n.DE: "PDF-Dateien und Scans tragen den Vermerk „Nur für …“.",
		i18n.EN: "PDF files and scans are stamped „Nur für …“ (for the recipient only).",
		i18n.RU: "На PDF и сканах стоит отметка «Nur für …» (только для получателя)."},
	"page.zip_too_big": {i18n.DE: "Zu groß für ein ZIP-Archiv. Bitte laden Sie die Dokumente einzeln herunter.",
		i18n.EN: "Too big for one ZIP archive. Please download the documents one by one.",
		i18n.RU: "Слишком много для одного ZIP. Скачайте документы по одному."},
	"page.busy": {i18n.DE: "Gerade werden andere Downloads vorbereitet. Bitte versuchen Sie es in einer Minute erneut.",
		i18n.EN: "Other downloads are being prepared right now. Please try again in a minute.",
		i18n.RU: "Сейчас готовятся другие загрузки. Попробуйте ещё раз через минуту."},

	"title." + PurposeFlat: {i18n.DE: "Unterlagen für die Wohnungsbewerbung", i18n.EN: "Documents for the flat application",
		i18n.RU: "Документы для заявки на квартиру"},
	"title." + PurposeTax: {i18n.DE: "Unterlagen für die Steuererklärung", i18n.EN: "Documents for the tax return",
		i18n.RU: "Документы для налоговой декларации"},
	"title." + PurposeInsurer: {i18n.DE: "Unterlagen für die Versicherung", i18n.EN: "Documents for the insurer",
		i18n.RU: "Документы для страховой"},
	"title." + PurposeAuthorit: {i18n.DE: "Unterlagen für die Behörde", i18n.EN: "Documents for the authority",
		i18n.RU: "Документы для ведомства"},
	"title." + PurposeOther: {i18n.DE: "Freigegebene Unterlagen", i18n.EN: "Shared documents", i18n.RU: "Документы"},
})

// Langs are the recipient page languages, the default first: the languages of the page catalogue.
var Langs = pageLangs()

func pageLangs() []string {
	out := []string{string(DefaultLang)}
	for _, l := range page.Languages() {
		if l != DefaultLang {
			out = append(out, string(l))
		}
	}
	slices.Sort(out[1:])
	return out
}

// ParseLang returns a link's language as the canonical tag, DefaultLang for "", ErrInvalid (lang)
// for a language the page has no texts in.
func ParseLang(s string) (string, error) {
	if s == "" {
		return string(DefaultLang), nil
	}
	l, err := i18n.Parse(s)
	if err != nil || !page.Has(l) {
		return "", fmt.Errorf("%w: lang", ErrInvalid)
	}
	return string(l), nil
}

// pageIn is the page catalogue in lang, falling back to the default language, then en.
func pageIn(lang string) i18n.Localizer {
	loc := i18n.Locale(lang)
	if !page.Has(loc) {
		loc = DefaultLang
	}
	return page.ForChain(i18n.Chain(loc, DefaultLang))
}

func textsFor(lang string) pageTexts {
	l := pageIn(lang)
	t := func(key string) string { return l.T(key, nil) }
	return pageTexts{Lang: string(l.Locale()), For: t("page.for"), ValidUntil: t("page.valid_until"), Files: t("page.files"),
		Download: t("page.download"), DownloadAll: t("page.download_all"), Empty: t("page.empty"),
		PINTitle: t("page.pin_title"), PINLabel: t("page.pin_label"), PINSubmit: t("page.pin_submit"),
		PINWrong: t("page.pin_wrong"), EndedTitle: t("page.ended_title"), EndedText: t("page.ended_text"),
		Privacy: t("page.privacy"), NotFoundTitle: t("page.not_found_title"), NotFoundText: t("page.not_found_text"),
		Watermark: t("page.watermark"), ZipTooBig: t("page.zip_too_big"), Busy: t("page.busy")}
}

// defaultTitle is what the recipient's page is headed with when the creator gave no title.
func defaultTitle(purpose, lang string) string {
	key := "title." + purpose
	if _, ok := page.Text(key); !ok {
		return ""
	}
	return pageIn(lang).T(key, nil)
}
