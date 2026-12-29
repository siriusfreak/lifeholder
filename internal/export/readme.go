package export

import (
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Legal sources the README cites (checked on gesetze-im-internet.de, 2026-11-22).
var (
	srcAO149  = "§ 149 Abs. 2 Satz 1, Abs. 3 AO — https://www.gesetze-im-internet.de/ao_1977/__149.html"
	srcEGAO   = "Art. 97 § 36 Abs. 3 EGAO — https://www.gesetze-im-internet.de/aoeg_1977/art_97__36.html"
	srcAO108  = "§ 108 Abs. 3 AO — https://www.gesetze-im-internet.de/ao_1977/__108.html"
	srcStBG57 = "§ 57 Abs. 1 StBerG — https://www.gesetze-im-internet.de/stberg/__57.html"
	srcAO147a = "§ 147a Abs. 1 AO — https://www.gesetze-im-internet.de/ao_1977/__147a.html"
)

// nextWorkday moves a deadline off a Saturday or Sunday (§ 108 Abs. 3 AO). Public holidays are not
// looked at: the two deadlines below (end of February, 31 July) have none in Berlin.
func nextWorkday(d time.Time) time.Time {
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// AdvisorDeadline is the latest filing day of the income tax return for year when a Steuerberater makes
// it: § 149 Abs. 3 AO — the last day of February of the second year after; for 2023 and 2024 the
// extension of Art. 97 § 36 Abs. 3 Nr. 1 EGAO (31 May 2025, 30 April 2026). ok is false for years before
// 2023 (long past; the EGAO table applies).
func AdvisorDeadline(year int) (time.Time, bool) {
	switch {
	case year == 2023:
		return nextWorkday(time.Date(2025, 5, 31, 0, 0, 0, 0, time.UTC)), true
	case year == 2024:
		return nextWorkday(time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC)), true
	case year >= 2025:
		// The day before 1 March of year+2.
		return nextWorkday(time.Date(year+2, 3, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)), true
	}
	return time.Time{}, false
}

// OwnDeadline is the deadline without an advisor for year ≥ 2025: seven months after the year, 31 July
// (§ 149 Abs. 2 Satz 1 AO).
func OwnDeadline(year int) (time.Time, bool) {
	if year < 2025 {
		return time.Time{}, false
	}
	return nextWorkday(time.Date(year+1, 7, 31, 0, 0, 0, 0, time.UTC)), true
}

type readmeText struct {
	title, generated, person, partner, preset, presetFull, presetTax, scopeOwn, scopeHH, mailOn, mailOff,
	filesOff, inside, colTable, colRows, colFiles, docs, summaries, howTitle, how, privacyTitle, privacy,
	taxTitle, taxIntro, taxAdvisor, taxOwn, taxPassed, taxSecrecy, taxKeep, skippedTitle, skippedNone,
	sourcesTitle string
	skipReason map[string]string
}

// readmeTexts are the README in each archive language (Langs, readme_test keeps them in step).
var readmeTexts = i18n.Variants[readmeText]{
	i18n.DE: {
		title: "lifeholder — Datenexport", generated: "Erstellt", person: "Für", partner: "Partner/in",
		preset: "Umfang", presetFull: "vollständig", presetTax: "für den Steuerberater, Steuerjahr %d",
		scopeOwn: "nur eigene Daten", scopeHH: "eigene Daten und die gemeinsamen Daten des Haushalts",
		mailOn: "E-Mails: enthalten (nur das eigene Postfach, ausdrücklich bestätigt)", mailOff: "E-Mails: nicht enthalten",
		filesOff: "Die Dateien der Dokumente sind nicht enthalten (nur die Liste).",
		inside:   "Inhalt", colTable: "Tabelle", colRows: "Zeilen", colFiles: "Dateien",
		docs:      "Dokumente: %d in der Liste `documents/index.csv`, davon %d Dateien (%s) im Ordnerbaum `documents/<Jahr>/<Art>/`.",
		summaries: "Zusammenfassungen (`summaries/`, HTML, im Browser öffnen und drucken):",
		howTitle:  "So lesen Sie die Dateien",
		how: "- Jede Tabelle gibt es zweimal: **CSV** für Tabellenkalkulationen (Trennzeichen `;`, UTF-8 mit BOM, " +
			"Dezimaltrennzeichen `%s`, Datum `JJJJ-MM-TT`; Excel: Daten → Aus Text/CSV) und **JSON** mit exakten Werten " +
			"(Beträge als Dezimal-Zeichenkette mit Punkt, Datum ISO 8601, `null` = unbekannt).\n" +
			"- Spalten `owner` (`me` = %s; Zeilen anderer Mitglieder tragen deren Namen: %s, alle unter `members` in " +
			"`manifest.json`) und `shared` (gemeinsam im Haushalt) stehen in jeder Tabelle vorne.\n" +
			"- `manifest.json` listet jede Tabelle mit Spalten, Typen und Zeilenzahl und jede Datei mit SHA-256 " +
			"(prüfen: `sha256sum <Datei>`). `schema_version` = %d; das JSON-Schema steht in `schema/export-v1.schema.json`.\n" +
			"- Das Archiv braucht lifeholder nicht: alle Formate sind offen (CSV, JSON, PDF, HTML, Markdown).",
		privacyTitle: "Datenschutz",
		privacy: "Private Daten anderer Mitglieder sind nie enthalten, gemeinsame nur, wenn angekreuzt. E-Mails und aus " +
			"E-Mails erzeugte Dokumente stehen nur im Archiv ihres Postfachinhabers und nur, wenn er das für diesen " +
			"Export ausdrücklich bestätigt hat. Das Archiv ist nicht verschlüsselt: sicher aufbewahren und nur " +
			"verschlüsselt weitergeben.",
		taxTitle: "Für den Steuerberater",
		taxIntro: "Enthalten sind für %d: die Steuerposten (`tax/items.csv`) mit Belegen, die Ausfüllhilfe " +
			"(`summaries/`), die steuerlich relevanten Dokumente, die steuerlich markierten Buchungen und die " +
			"Lohnabrechnungen. Die Werte sind Selbsthilfe, keine Beratung — bitte prüfen.",
		taxAdvisor: "Abgabefrist mit Steuerberater: %s (%s).",
		taxOwn:     "Abgabefrist ohne Steuerberater: %s (§ 149 Abs. 2 Satz 1 AO).",
		taxPassed:  "Diese Frist ist bereits verstrichen.",
		taxSecrecy: "Steuerberater sind zur Verschwiegenheit über alles verpflichtet, was ihnen bei der Berufsausübung " +
			"bekannt wird (§ 57 Abs. 1 StBerG).",
		taxKeep: "Aufbewahrungspflicht für Privatpersonen nach § 147a AO erst bei Überschusseinkünften über 500 000 € " +
			"im Jahr (bei Zusammenveranlagung je Ehegatte): dann sechs Jahre.",
		skippedTitle: "Ausgelassen", skippedNone: "Nichts.", sourcesTitle: "Rechtsquellen",
		skipReason: map[string]string{SkipTooLarge: "Archivgrenze erreicht", SkipUnreadable: "Datei nicht lesbar",
			SkipMail: "aus E-Mail (nicht angekreuzt)", SkipSource: "Modul nicht lesbar", SkipSummary: "Zusammenfassung nicht erstellbar",
			SkipHousehold: "enthält Daten anderer Mitglieder (Haushaltsdaten nicht angekreuzt)", SkipLimit: "nur die neuesten Einträge (Lesegrenze des Moduls)"},
	},
	i18n.EN: {
		title: "lifeholder — data export", generated: "Generated", person: "For", partner: "Partner",
		preset: "Scope", presetFull: "full", presetTax: "for the tax advisor (Steuerberater), tax year %d",
		scopeOwn: "own data only", scopeHH: "own data and the household's shared data",
		mailOn: "Mail: included (own mailbox only, explicitly confirmed)", mailOff: "Mail: not included",
		filesOff: "Document files are not included (the list only).",
		inside:   "Contents", colTable: "Table", colRows: "Rows", colFiles: "Files",
		docs:      "Documents: %d in the list `documents/index.csv`, %d of them as files (%s) in the tree `documents/<year>/<type>/`.",
		summaries: "Summaries (`summaries/`, HTML: open in a browser and print):",
		howTitle:  "How to read the files",
		how: "- Every table comes twice: **CSV** for spreadsheets (delimiter `;`, UTF-8 with BOM, decimal separator `%s`, " +
			"dates `YYYY-MM-DD`) and **JSON** with exact values (amounts as decimal strings with a point, ISO 8601 dates, " +
			"`null` = unknown).\n" +
			"- Columns `owner` (`me` = %s; another member's rows carry their name: %s, all listed under `members` in " +
			"`manifest.json`) and `shared` (shared in the household) come first in every table.\n" +
			"- `manifest.json` lists every table with columns, types and row count, and every file with its SHA-256 " +
			"(check: `sha256sum <file>`). `schema_version` = %d; the JSON Schema is `schema/export-v1.schema.json`.\n" +
			"- The archive does not need lifeholder: every format is open (CSV, JSON, PDF, HTML, Markdown).",
		privacyTitle: "Privacy",
		privacy: "Other members' private data is never included, shared data only when ticked. Mail and documents made " +
			"from mail are only in their mailbox owner's archive, and only when they confirmed it for this export. " +
			"The archive is not encrypted: keep it safe and pass it on encrypted only.",
		taxTitle: "For the tax advisor",
		taxIntro: "Included for %d: the tax items (`tax/items.csv`) with their evidence, the filling sheet " +
			"(`summaries/`), the tax-relevant documents, the tax-tagged bookings and the payslips. The figures are " +
			"self-help, not advice — please check.",
		taxAdvisor: "Filing deadline with a tax advisor: %s (%s).",
		taxOwn:     "Filing deadline without an advisor: %s (§ 149 Abs. 2 Satz 1 AO).",
		taxPassed:  "This deadline has passed.",
		taxSecrecy: "Tax advisors must keep secret everything they learn in their work (§ 57 Abs. 1 StBerG).",
		taxKeep: "Private persons must keep records under § 147a AO only with surplus income (Überschusseinkünfte) " +
			"above €500,000 a year (per spouse when assessed jointly): then six years.",
		skippedTitle: "Left out", skippedNone: "Nothing.", sourcesTitle: "Legal sources",
		skipReason: map[string]string{SkipTooLarge: "archive limit reached", SkipUnreadable: "file unreadable",
			SkipMail: "from mail (not ticked)", SkipSource: "module unreadable", SkipSummary: "summary failed",
			SkipHousehold: "holds other members' data (household data not ticked)", SkipLimit: "newest records only (module read limit)"},
	},
	i18n.RU: {
		title: "lifeholder — экспорт данных", generated: "Создан", person: "Для", partner: "Партнёр",
		preset: "Объём", presetFull: "полный", presetTax: "для Steuerberater, налоговый год %d",
		scopeOwn: "только свои данные", scopeHH: "свои данные и общие данные семьи",
		mailOn: "Почта: включена (только свой ящик, подтверждено явно)", mailOff: "Почта: не включена",
		filesOff: "Файлы документов не включены (только список).",
		inside:   "Содержимое", colTable: "Таблица", colRows: "Строк", colFiles: "Файлы",
		docs:      "Документы: %d в списке `documents/index.csv`, из них %d файлов (%s) в дереве `documents/<год>/<тип>/`.",
		summaries: "Сводки (`summaries/`, HTML: открыть в браузере и распечатать):",
		howTitle:  "Как читать файлы",
		how: "- Каждая таблица есть дважды: **CSV** для таблиц (разделитель `;`, UTF-8 с BOM, десятичный разделитель `%s`, " +
			"даты `ГГГГ-ММ-ДД`) и **JSON** с точными значениями (суммы — десятичной строкой с точкой, даты ISO 8601, " +
			"`null` — неизвестно).\n" +
			"- Столбцы `owner` (`me` = %s; строки других членов семьи подписаны их именем: %s, все перечислены в " +
			"`members` в `manifest.json`) и `shared` (общее в семье) идут первыми в каждой таблице.\n" +
			"- `manifest.json` перечисляет таблицы со столбцами, типами и числом строк и каждый файл с SHA-256 " +
			"(проверка: `sha256sum <файл>`). `schema_version` = %d; JSON Schema — `schema/export-v1.schema.json`.\n" +
			"- Архиву не нужен lifeholder: все форматы открытые (CSV, JSON, PDF, HTML, Markdown).",
		privacyTitle: "Приватность",
		privacy: "Личные данные других членов семьи не попадают никогда, общие — только если отмечено. Почта и документы из почты " +
			"есть только в архиве владельца ящика и только если он явно подтвердил это для этого экспорта. Архив не " +
			"зашифрован: храните его надёжно и передавайте только зашифрованным.",
		taxTitle: "Для Steuerberater",
		taxIntro: "Для %d включены: налоговые позиции (`tax/items.csv`) с доказательствами, Ausfüllhilfe (`summaries/`), " +
			"налоговые документы, помеченные налоговой меткой списания и расчётные листки. Цифры — самопомощь, не " +
			"консультация: проверьте.",
		taxAdvisor: "Срок подачи с Steuerberater: %s (%s).",
		taxOwn:     "Срок подачи без Steuerberater: %s (§ 149 Abs. 2 Satz 1 AO).",
		taxPassed:  "Этот срок уже прошёл.",
		taxSecrecy: "Steuerberater обязан хранить в тайне всё, что узнал в работе (§ 57 Abs. 1 StBerG).",
		taxKeep: "Обязанность хранить бумаги для частных лиц по § 147a AO — только при Überschusseinkünfte свыше " +
			"500 000 € в год (при совместной оценке — у каждого супруга): тогда шесть лет.",
		skippedTitle: "Пропущено", skippedNone: "Ничего.", sourcesTitle: "Правовые источники",
		skipReason: map[string]string{SkipTooLarge: "достигнут предел архива", SkipUnreadable: "файл не читается",
			SkipMail: "из почты (не отмечено)", SkipSource: "модуль не читается", SkipSummary: "сводка не построилась",
			SkipHousehold: "содержит данные других членов семьи (общие данные не отмечены)", SkipLimit: "только последние записи (предел чтения модуля)"},
	},
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// readme writes README.<lang>.md from the manifest.
func readme(lang string, m Manifest, now time.Time) string {
	t := readmeTexts.PickChain(langChain(lang))
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("# %s\n\n", t.title)
	w("- %s: %s\n", t.generated, m.GeneratedAt)
	w("- %s: %s\n", t.person, m.Person)
	if m.Partner != "" {
		w("- %s: %s\n", t.partner, m.Partner)
	}
	preset := t.presetFull
	if m.Preset == PresetTaxAdvisor && m.TaxYear != nil {
		preset = fmt.Sprintf(t.presetTax, *m.TaxYear)
	}
	w("- %s: %s\n", t.preset, preset)
	if m.IncludeHousehold {
		w("- %s\n", t.scopeHH)
	} else {
		w("- %s\n", t.scopeOwn)
	}
	if m.IncludeMail {
		w("- %s\n", t.mailOn)
	} else {
		w("- %s\n", t.mailOff)
	}
	w("- schema_version: %d\n\n", m.SchemaVersion)

	if m.Preset == PresetTaxAdvisor && m.TaxYear != nil {
		y := *m.TaxYear
		w("## %s\n\n%s\n\n", t.taxTitle, fmt.Sprintf(t.taxIntro, y))
		if d, ok := AdvisorDeadline(y); ok {
			src := "§ 149 Abs. 3 AO"
			if y < 2025 {
				src = "Art. 97 § 36 Abs. 3 EGAO"
			}
			w("- %s", fmt.Sprintf(t.taxAdvisor, d.Format("02.01.2006"), src))
			if d.Before(now) {
				w(" %s", t.taxPassed)
			}
			w("\n")
		}
		if d, ok := OwnDeadline(y); ok {
			w("- %s", fmt.Sprintf(t.taxOwn, d.Format("02.01.2006")))
			if d.Before(now) {
				w(" %s", t.taxPassed)
			}
			w("\n")
		}
		w("- %s\n- %s\n\n", t.taxSecrecy, t.taxKeep)
	}

	w("## %s\n\n| %s | %s | %s |\n|---|---:|---|\n", t.inside, t.colTable, t.colRows, t.colFiles)
	for _, tb := range m.Tables {
		w("| %s (`%s`) | %d | `%s`, `%s` |\n", mdCell(tb.Title), tb.Name, tb.Rows, tb.CSV, tb.JSON)
	}
	w("\n")
	if m.Documents.Index != "" {
		w(t.docs+"\n", m.Documents.Count, m.Documents.Files, humanBytes(m.Documents.Bytes))
		if !m.IncludeFiles {
			w("%s\n", t.filesOff)
		}
		w("\n")
	}
	if len(m.Summaries) > 0 {
		w("%s\n\n", t.summaries)
		for _, s := range m.Summaries {
			w("- `%s`\n", s.Path)
		}
		w("\n")
	}
	w("## %s\n\n", t.howTitle)
	w(t.how+"\n\n", m.CSV.DecimalSeparator, mdCell(m.Person), mdCell(orDash(otherOwners(m))), m.SchemaVersion)
	w("## %s\n\n%s\n\n", t.privacyTitle, t.privacy)
	w("## %s\n\n", t.skippedTitle)
	if len(m.Skipped) == 0 {
		w("%s\n\n", t.skippedNone)
	} else {
		for _, s := range m.Skipped {
			label := s.ID
			if s.Title != "" {
				label = s.Title + " (" + s.ID + ")"
			}
			w("- %s: %s — %s\n", s.Kind, mdCell(label), t.skipReason[s.Reason])
		}
		w("\n")
	}
	if m.Preset == PresetTaxAdvisor {
		w("## %s\n\n", t.sourcesTitle)
		for _, s := range []string{srcAO149, srcEGAO, srcAO108, srcStBG57, srcAO147a} {
			w("- %s\n", s)
		}
	}
	return b.String()
}

// otherOwners are the owner column's values of the other members, in member order.
func otherOwners(m Manifest) string {
	var out []string
	for _, x := range m.Members {
		if !x.Me {
			out = append(out, x.Owner)
		}
	}
	return strings.Join(out, ", ")
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// mdCell keeps a value from breaking the Markdown table or adding markup.
func mdCell(s string) string {
	r := strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ", "`", "'", "<", "‹", ">", "›")
	return r.Replace(s)
}
