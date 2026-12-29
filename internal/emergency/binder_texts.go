package emergency

import (
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The binder's texts in ru / en / de. German legal terms stay German in every language (§9.8).

func dict(lang string) map[string]string {
	base := map[string]string{}
	for k, v := range binderDict["en"] {
		base[k] = v
	}
	for k, v := range binderDict[lang] {
		base[k] = v
	}
	if d := stepsLex().disclaimer; d != nil {
		if v := pickLang(d, lang); v != "" {
			base["steps.disclaimer"] = v
		}
	}
	return base
}

// BinderDocTypeLabel is the binder's own label for a document kind in lang, without falling
// back to English; "" when that locale has none.
func BinderDocTypeLabel(lang, kind string) string { return binderDict[lang]["enum.doc_type."+kind] }

var binderDict = map[string]map[string]string{
	"ru": {
		"title":     "Папка на случай ЧП (Notfallordner)",
		"subtitle":  "Что есть и куда звонить",
		"generated": "составлено",
		"nopw": "Здесь нет паролей, PIN-кодов и доступов к онлайн-банку — и не должно быть. Для доступа к счетам " +
			"нужны доверенность (Vollmacht) или Erbschein, а не пароль.",
		"release.open":                          "Папка открыта по таймеру отсутствия:",
		"release.away":                          "последний вход",
		"private.hint":                          "Часть записей видите только вы: они станут видны супругу, когда сработает таймер.",
		"empty":                                 "В папке пока ничего нет: отметьте записи в разделе «Папка ЧП».",
		"num.112":                               "скорая и пожарные",
		"num.110":                               "полиция",
		"num.116117":                            "дежурный врач (ärztlicher Bereitschaftsdienst)",
		"steps.title":                           "Первые шаги",
		"steps.disclaimer":                      "Не юридическая консультация.",
		"footer":                                "Lifeholder · Notfallordner. Обновляйте раз в год. Оригиналы документов хранятся там, где указано у каждой записи.",
		"flag.gone":                             "больше нет в реестре",
		"flag.asof":                             "данные на",
		"location":                              "Где лежит",
		"note":                                  "Пометка",
		"section.contacts":                      "Кому звонить",
		"section.accounts":                      "Банковские счета и карты",
		"section.brokers":                       "Брокеры и депо",
		"section.insurance":                     "Страховки",
		"section.health":                        "Медицинская страховка",
		"section.pension":                       "Пенсия",
		"section.income":                        "Работодатели",
		"section.housing":                       "Жильё: аренда и Kaution",
		"section.contracts":                     "Договоры",
		"section.subscriptions":                 "Подписки",
		"section.claims":                        "Нам должны",
		"section.documents":                     "Документы и где лежат оригиналы",
		"section.other":                         "Прочее",
		"field.provider":                        "Организация",
		"field.iban_tail":                       "IBAN (конец)",
		"field.account_kind":                    "Тип",
		"field.account_ref":                     "Номер счёта",
		"field.currency":                        "Валюта",
		"field.contract_no":                     "Номер договора",
		"field.customer_no":                     "Номер клиента",
		"field.member_no":                       "Krankenversichertennummer",
		"field.address":                         "Адрес",
		"field.phone":                           "Телефон",
		"field.email":                           "E-mail",
		"field.website":                         "Сайт",
		"field.reference":                       "Номер / ссылка",
		"field.counterparty":                    "Кто должен",
		"field.amount":                          "Сумма",
		"field.cadence":                         "Периодичность",
		"field.category":                        "Вид",
		"field.status":                          "Статус",
		"field.receivable_kind":                 "Вид",
		"field.doc_type":                        "Тип документа",
		"field.start":                           "Начало",
		"field.end":                             "Конец срока",
		"field.cancel_by":                       "Расторгнуть до",
		"field.cancel_effective":                "Расторгнут с",
		"field.notice":                          "Срок уведомления",
		"field.expected_by":                     "Ожидается к",
		"field.claim_deadline":                  "Заявить до",
		"field.doc_date":                        "Дата документа",
		"field.last_payslip":                    "Последний Lohnzettel",
		"field.bav":                             "Betriebsrente (bAV)",
		"field.shared":                          "Общий",
		"enum.any.yes":                          "да",
		"unit.day":                              "дн.",
		"unit.week":                             "нед.",
		"unit.month":                            "мес.",
		"unit.year":                             "г.",
		"unit.monthend":                         "к концу месяца",
		"enum.cadence.weekly":                   "еженедельно",
		"enum.cadence.monthly":                  "ежемесячно",
		"enum.cadence.quarterly":                "раз в квартал",
		"enum.cadence.halfyearly":               "раз в полгода",
		"enum.cadence.yearly":                   "ежегодно",
		"enum.account_kind.checking":            "текущий (Girokonto)",
		"enum.account_kind.savings":             "сберегательный",
		"enum.account_kind.card":                "кредитная карта",
		"enum.account_kind.wallet":              "PayPal",
		"enum.account_kind.bnpl":                "Klarna",
		"enum.account_kind.other":               "другое",
		"enum.status.active":                    "действует",
		"enum.status.suggested":                 "не подтверждено",
		"enum.status.cancelled":                 "расторгнут",
		"enum.status.open":                      "ожидается",
		"enum.status.claimed":                   "заявлено",
		"enum.receivable_kind.deposit":          "Kaution",
		"enum.receivable_kind.loan_to_person":   "заём человеку",
		"enum.receivable_kind.rail_comp":        "компенсация за поезд",
		"enum.receivable_kind.flight_comp":      "компенсация за рейс",
		"enum.receivable_kind.reimbursement":    "возмещение",
		"enum.receivable_kind.insurance_payout": "выплата страховой",
		"enum.receivable_kind.bonus":            "бонус",
		"enum.receivable_kind.other":            "другое",
		"enum.doc_type.insurance":               "страховой полис",
		"enum.doc_type.contract":                "договор",
		"enum.doc_type.tax_notice":              "Steuerbescheid",
		"enum.doc_type.bank_letter":             "письмо банка",
		"enum.doc_type.other":                   "другое",
		"enum.doc_type.unknown":                 "без типа",
		"enum.category.rent":                    "аренда",
		"enum.category.insurance":               "страховка",
		"enum.category.telecom":                 "связь",
		"enum.category.utilities":               "коммунальные",
		"enum.category.fitness":                 "спорт",
		"enum.category.loan":                    "кредит",
		"enum.category.membership":              "членство",
		"enum.category.streaming":               "стриминг",
		"enum.category.software":                "софт",
		"enum.category.news":                    "новости",
		"enum.category.broadcast":               "Rundfunkbeitrag",
		"enum.category.mobility":                "транспорт",
		"enum.category.other":                   "другое",
		"enum.doc_type.passport":                "загранпаспорт / паспорт",
		"enum.doc_type.id_card":                 "ID-карта",
		"enum.doc_type.residence_permit":        "Aufenthaltserlaubnis",
		"enum.doc_type.blue_card":               "Blaue Karte EU",
		"enum.doc_type.settlement_permit":       "Niederlassungserlaubnis",
		"enum.doc_type.eu_permanent":            "Daueraufenthalt-EU",
		"enum.doc_type.fiktion":                 "Fiktionsbescheinigung",
		"enum.doc_type.driving_licence":         "водительские права",
		"enum.doc_type.eat_pin_letter":          "PIN-письмо eAT",
		"enum.doc_type.health_card":             "карта больничной кассы",
		"enum.category.bav":                     "Betriebsrente (bAV)",
		"enum.category.riester":                 "Riester",
		"enum.category.ruerup":                  "Rürup",
		"enum.category.private":                 "частная пенсия",
	},
	"en": {
		"title":     "Emergency binder (Notfallordner)",
		"subtitle":  "What we have and whom to call",
		"generated": "made on",
		"nopw": "This binder holds no passwords, PINs or online-banking logins, and never should. Access to " +
			"accounts takes a power of attorney (Vollmacht) or an Erbschein, not a password.",
		"release.open":                          "Opened by the inactivity switch:",
		"release.away":                          "last seen",
		"private.hint":                          "Some entries are visible to you only: your spouse sees them once the inactivity switch fires.",
		"empty":                                 "Nothing is in the binder yet: mark entries under «Emergency binder».",
		"num.112":                               "ambulance and fire brigade",
		"num.110":                               "police",
		"num.116117":                            "out-of-hours doctor (ärztlicher Bereitschaftsdienst)",
		"steps.title":                           "First steps",
		"steps.disclaimer":                      "Not legal advice.",
		"footer":                                "Lifeholder · Notfallordner. Review it once a year. Originals are kept where each entry says.",
		"flag.gone":                             "no longer in the register",
		"flag.asof":                             "as of",
		"location":                              "Kept at",
		"note":                                  "Note",
		"section.contacts":                      "Whom to call",
		"section.accounts":                      "Bank accounts and cards",
		"section.brokers":                       "Brokers and securities accounts",
		"section.insurance":                     "Insurances",
		"section.health":                        "Health insurance",
		"section.pension":                       "Pension",
		"section.income":                        "Employers",
		"section.housing":                       "Home: rent and Kaution",
		"section.contracts":                     "Contracts",
		"section.subscriptions":                 "Subscriptions",
		"section.claims":                        "Money owed to us",
		"section.documents":                     "Documents and where the originals are",
		"section.other":                         "Other",
		"field.provider":                        "Organisation",
		"field.iban_tail":                       "IBAN (end)",
		"field.account_kind":                    "Kind",
		"field.account_ref":                     "Account number",
		"field.currency":                        "Currency",
		"field.contract_no":                     "Contract number",
		"field.customer_no":                     "Customer number",
		"field.member_no":                       "Krankenversichertennummer",
		"field.address":                         "Address",
		"field.phone":                           "Phone",
		"field.email":                           "E-mail",
		"field.website":                         "Website",
		"field.reference":                       "Number / reference",
		"field.counterparty":                    "Owed by",
		"field.amount":                          "Amount",
		"field.cadence":                         "Billed",
		"field.category":                        "Kind",
		"field.status":                          "Status",
		"field.receivable_kind":                 "Kind",
		"field.doc_type":                        "Document type",
		"field.start":                           "Start",
		"field.end":                             "Term ends",
		"field.cancel_by":                       "Cancel by",
		"field.cancel_effective":                "Cancelled as of",
		"field.notice":                          "Notice period",
		"field.expected_by":                     "Expected by",
		"field.claim_deadline":                  "Claim by",
		"field.doc_date":                        "Document date",
		"field.last_payslip":                    "Last payslip",
		"field.bav":                             "Betriebsrente (bAV)",
		"field.shared":                          "Joint",
		"enum.any.yes":                          "yes",
		"unit.day":                              "days",
		"unit.week":                             "weeks",
		"unit.month":                            "months",
		"unit.year":                             "years",
		"unit.monthend":                         "to the end of a month",
		"enum.cadence.weekly":                   "weekly",
		"enum.cadence.monthly":                  "monthly",
		"enum.cadence.quarterly":                "quarterly",
		"enum.cadence.halfyearly":               "every six months",
		"enum.cadence.yearly":                   "yearly",
		"enum.account_kind.checking":            "current account (Girokonto)",
		"enum.account_kind.savings":             "savings",
		"enum.account_kind.card":                "credit card",
		"enum.account_kind.wallet":              "PayPal",
		"enum.account_kind.bnpl":                "Klarna",
		"enum.account_kind.other":               "other",
		"enum.status.active":                    "running",
		"enum.status.suggested":                 "unconfirmed",
		"enum.status.cancelled":                 "cancelled",
		"enum.status.open":                      "expected",
		"enum.status.claimed":                   "claimed",
		"enum.receivable_kind.deposit":          "Kaution",
		"enum.receivable_kind.loan_to_person":   "loan to a person",
		"enum.receivable_kind.rail_comp":        "rail compensation",
		"enum.receivable_kind.flight_comp":      "flight compensation",
		"enum.receivable_kind.reimbursement":    "reimbursement",
		"enum.receivable_kind.insurance_payout": "insurance payout",
		"enum.receivable_kind.bonus":            "bonus",
		"enum.receivable_kind.other":            "other",
		"enum.doc_type.insurance":               "insurance policy",
		"enum.doc_type.contract":                "contract",
		"enum.doc_type.tax_notice":              "Steuerbescheid",
		"enum.doc_type.bank_letter":             "bank letter",
		"enum.doc_type.other":                   "other",
		"enum.doc_type.unknown":                 "untyped",
		"enum.category.rent":                    "rent",
		"enum.category.insurance":               "insurance",
		"enum.category.telecom":                 "phone and internet",
		"enum.category.utilities":               "utilities",
		"enum.category.fitness":                 "fitness",
		"enum.category.loan":                    "loan",
		"enum.category.membership":              "membership",
		"enum.category.streaming":               "streaming",
		"enum.category.software":                "software",
		"enum.category.news":                    "news",
		"enum.category.broadcast":               "Rundfunkbeitrag",
		"enum.category.mobility":                "mobility",
		"enum.category.other":                   "other",
		"enum.doc_type.passport":                "passport",
		"enum.doc_type.id_card":                 "ID card",
		"enum.doc_type.residence_permit":        "Aufenthaltserlaubnis",
		"enum.doc_type.blue_card":               "Blaue Karte EU",
		"enum.doc_type.settlement_permit":       "Niederlassungserlaubnis",
		"enum.doc_type.eu_permanent":            "Daueraufenthalt-EU",
		"enum.doc_type.fiktion":                 "Fiktionsbescheinigung",
		"enum.doc_type.driving_licence":         "driving licence",
		"enum.doc_type.eat_pin_letter":          "eAT PIN letter",
		"enum.doc_type.health_card":             "health insurance card",
		"enum.category.bav":                     "Betriebsrente (bAV)",
		"enum.category.riester":                 "Riester",
		"enum.category.ruerup":                  "Rürup",
		"enum.category.private":                 "private pension",
	},
	"de": {
		"title":     "Notfallordner",
		"subtitle":  "Was es gibt und wen man anruft",
		"generated": "erstellt am",
		"nopw": "Dieser Ordner enthält keine Passwörter, PINs oder Online-Banking-Zugänge — und soll es nie. Für den " +
			"Zugang zu Konten braucht es eine Vollmacht oder einen Erbschein, kein Passwort.",
		"release.open":                          "Durch den Abwesenheits-Schalter geöffnet:",
		"release.away":                          "zuletzt aktiv",
		"private.hint":                          "Einige Einträge sehen nur Sie: der Ehepartner sieht sie, sobald der Abwesenheits-Schalter auslöst.",
		"empty":                                 "Der Ordner ist noch leer: Einträge im Bereich «Notfallordner» markieren.",
		"num.112":                               "Rettungsdienst und Feuerwehr",
		"num.110":                               "Polizei",
		"num.116117":                            "ärztlicher Bereitschaftsdienst",
		"steps.title":                           "Erste Schritte",
		"steps.disclaimer":                      "Keine Rechtsberatung.",
		"footer":                                "Lifeholder · Notfallordner. Einmal im Jahr prüfen. Originale liegen dort, wo es beim Eintrag steht.",
		"flag.gone":                             "nicht mehr im Register",
		"flag.asof":                             "Stand",
		"location":                              "Aufbewahrt",
		"note":                                  "Hinweis",
		"section.contacts":                      "Wen anrufen",
		"section.accounts":                      "Bankkonten und Karten",
		"section.brokers":                       "Broker und Depots",
		"section.insurance":                     "Versicherungen",
		"section.health":                        "Krankenversicherung",
		"section.pension":                       "Rente",
		"section.income":                        "Arbeitgeber",
		"section.housing":                       "Wohnung: Miete und Kaution",
		"section.contracts":                     "Verträge",
		"section.subscriptions":                 "Abonnements",
		"section.claims":                        "Offene Forderungen",
		"section.documents":                     "Dokumente und wo die Originale liegen",
		"section.other":                         "Sonstiges",
		"field.provider":                        "Anbieter",
		"field.iban_tail":                       "IBAN (Ende)",
		"field.account_kind":                    "Art",
		"field.account_ref":                     "Kontonummer",
		"field.currency":                        "Währung",
		"field.contract_no":                     "Vertragsnummer",
		"field.customer_no":                     "Kundennummer",
		"field.member_no":                       "Krankenversichertennummer",
		"field.address":                         "Anschrift",
		"field.phone":                           "Telefon",
		"field.email":                           "E-Mail",
		"field.website":                         "Website",
		"field.reference":                       "Nummer / Referenz",
		"field.counterparty":                    "Schuldner",
		"field.amount":                          "Betrag",
		"field.cadence":                         "Zahlweise",
		"field.category":                        "Art",
		"field.status":                          "Status",
		"field.receivable_kind":                 "Art",
		"field.doc_type":                        "Dokumentart",
		"field.start":                           "Beginn",
		"field.end":                             "Laufzeitende",
		"field.cancel_by":                       "Kündigen bis",
		"field.cancel_effective":                "Gekündigt zum",
		"field.notice":                          "Kündigungsfrist",
		"field.expected_by":                     "Erwartet bis",
		"field.claim_deadline":                  "Geltend machen bis",
		"field.doc_date":                        "Datum",
		"field.last_payslip":                    "Letzte Gehaltsabrechnung",
		"field.bav":                             "Betriebsrente (bAV)",
		"field.shared":                          "Gemeinsam",
		"enum.any.yes":                          "ja",
		"unit.day":                              "Tage",
		"unit.week":                             "Wochen",
		"unit.month":                            "Monate",
		"unit.year":                             "Jahre",
		"unit.monthend":                         "zum Monatsende",
		"enum.cadence.weekly":                   "wöchentlich",
		"enum.cadence.monthly":                  "monatlich",
		"enum.cadence.quarterly":                "vierteljährlich",
		"enum.cadence.halfyearly":               "halbjährlich",
		"enum.cadence.yearly":                   "jährlich",
		"enum.account_kind.checking":            "Girokonto",
		"enum.account_kind.savings":             "Sparkonto",
		"enum.account_kind.card":                "Kreditkarte",
		"enum.account_kind.wallet":              "PayPal",
		"enum.account_kind.bnpl":                "Klarna",
		"enum.account_kind.other":               "Sonstiges",
		"enum.status.active":                    "läuft",
		"enum.status.suggested":                 "unbestätigt",
		"enum.status.cancelled":                 "gekündigt",
		"enum.status.open":                      "offen",
		"enum.status.claimed":                   "geltend gemacht",
		"enum.receivable_kind.deposit":          "Mietkaution",
		"enum.receivable_kind.loan_to_person":   "Privatdarlehen",
		"enum.receivable_kind.rail_comp":        "Fahrgastrechte",
		"enum.receivable_kind.flight_comp":      "Fluggastrechte",
		"enum.receivable_kind.reimbursement":    "Erstattung",
		"enum.receivable_kind.insurance_payout": "Versicherungsleistung",
		"enum.receivable_kind.bonus":            "Bonus",
		"enum.receivable_kind.other":            "Sonstiges",
		"enum.doc_type.insurance":               "Versicherungsschein",
		"enum.doc_type.contract":                "Vertrag",
		"enum.doc_type.tax_notice":              "Steuerbescheid",
		"enum.doc_type.bank_letter":             "Bankschreiben",
		"enum.doc_type.other":                   "Sonstiges",
		"enum.doc_type.unknown":                 "ohne Art",
		"enum.category.rent":                    "Miete",
		"enum.category.insurance":               "Versicherung",
		"enum.category.telecom":                 "Telefon und Internet",
		"enum.category.utilities":               "Energie und Wasser",
		"enum.category.fitness":                 "Fitness",
		"enum.category.loan":                    "Kredit",
		"enum.category.membership":              "Mitgliedschaft",
		"enum.category.streaming":               "Streaming",
		"enum.category.software":                "Software",
		"enum.category.news":                    "Nachrichten",
		"enum.category.broadcast":               "Rundfunkbeitrag",
		"enum.category.mobility":                "Mobilität",
		"enum.category.other":                   "Sonstiges",
		"enum.doc_type.passport":                "Reisepass",
		"enum.doc_type.id_card":                 "Personalausweis",
		"enum.doc_type.residence_permit":        "Aufenthaltserlaubnis",
		"enum.doc_type.blue_card":               "Blaue Karte EU",
		"enum.doc_type.settlement_permit":       "Niederlassungserlaubnis",
		"enum.doc_type.eu_permanent":            "Daueraufenthalt-EU",
		"enum.doc_type.fiktion":                 "Fiktionsbescheinigung",
		"enum.doc_type.driving_licence":         "Führerschein",
		"enum.doc_type.eat_pin_letter":          "PIN-Brief zum eAT",
		"enum.doc_type.health_card":             "Gesundheitskarte",
		"enum.category.bav":                     "Betriebsrente (bAV)",
		"enum.category.riester":                 "Riester-Rente",
		"enum.category.ruerup":                  "Rürup-Rente",
		"enum.category.private":                 "private Rentenversicherung",
	},
}

// The first steps of an emergency are the country pack's (ADR 0004 §3, emergency.steps in
// packs/<id>/data/emergency): each with its title and text per binder language and the law it
// cites, and the note under them (disclaimer, which replaces the core's «Not legal advice.»). They
// take no household, so they are the installation's pack's (one country per installation, owner
// decision 2), bound at the start by UseCatalogs. Without a pack the binder has no first steps.
var stepsKind = catalog.Kind[stepsFile, *stepsFile]{ID: "emergency.steps", Schema: 1, UniqueKeys: true,
	RequireSource: true, Check: checkSteps}

func init() { catalog.Declare(stepsKind) }

type stepsFile struct {
	catalog.Header `yaml:",inline"`
	Disclaimer     map[string]string `yaml:"disclaimer"`
	Entries        []stepEntry       `yaml:"entries"`
}

func (f *stepsFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

type stepEntry struct {
	catalog.Entry `yaml:",inline"`
	Cite          string            `yaml:"cite"`
	Title         map[string]string `yaml:"title"`
	Text          map[string]string `yaml:"text"`
}

func checkSteps(f *stepsFile) error {
	var errs []error
	for _, e := range f.Entries {
		for _, lang := range BinderLangs {
			if e.Title[lang] == "" || e.Text[lang] == "" {
				errs = append(errs, fmt.Errorf("entry %q: title and text need every binder language (%v)", e.Key, BinderLangs))
				break
			}
		}
		if e.Cite == "" {
			errs = append(errs, fmt.Errorf("entry %q: cite is empty", e.Key))
		}
	}
	return errors.Join(errs...)
}

type stepsLexicon struct {
	steps      []stepEntry
	disclaimer map[string]string
}

var activeSteps atomic.Pointer[stepsLexicon]

func stepsLex() *stepsLexicon {
	if l := activeSteps.Load(); l != nil {
		return l
	}
	return &stepsLexicon{}
}

// UseCatalogs binds the emergency first steps of the installation's country pack (its catalogue
// set; nil for an installation without a pack: none). The composition root calls it once at the
// start, after the packs are enabled.
func UseCatalogs(s *catalog.Set) error {
	l := &stepsLexicon{}
	files := catalog.Docs(s, stepsKind)
	if len(files) > 1 {
		return errors.New("emergency.steps: more than one file")
	}
	for _, f := range files {
		l.steps, l.disclaimer = f.Entries, f.Disclaimer
	}
	activeSteps.Store(l)
	return nil
}

// pickLang is a binder text in lang, else English.
func pickLang(t map[string]string, lang string) string {
	if s := t[lang]; s != "" {
		return s
	}
	return t["en"]
}

// legalSteps are the first steps of an emergency in the binder's language.
func legalSteps(lang string) []legalStep {
	steps := stepsLex().steps
	out := make([]legalStep, len(steps))
	for i, e := range steps {
		out[i] = legalStep{Title: pickLang(e.Title, lang), Text: pickLang(e.Text, lang), Cite: e.Cite}
	}
	return out
}
