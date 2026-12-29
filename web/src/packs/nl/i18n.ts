import { defineMessages } from '../../i18n/messages.ts'

// The Dutch pack's page (packs/nl, docs/packs/nl.md). The disclaimer is the pack's own text
// nl.disclaimer (packs/nl/texts_i18n.go, its Dutch in packs/nl/locales/nl.yaml): the web keeps a copy
// until a pack's disclaimer has an API (ADR 0004 §1). Dutch legal terms stay Dutch in every locale.
export const messages = defineMessages({
  en: {
    'nav.title': 'Netherlands',
    'page.title': 'The Dutch pack',
    'page.lead':
      'What lifeholder knows of the Netherlands for this household, and what it does not know yet.',
    household: 'This household: country {country}, region {region}, time zone {zone}.',
    'disclaimer.title': 'Not advice',
    disclaimer:
      'lifeholder helps you keep your own household’s records. It is not tax, legal or financial advice, and no adviser has checked what it shows. Dutch values marked “to verify” have not been checked by a second reviewer yet. Check the official sources (Belastingdienst, Rijksoverheid) before you act.',
    'disclaimer.original': 'In Dutch',
    'covers.title': 'What the pack covers',
    'covers.deadlines':
      'Deadlines by the Algemene termijnenwet: a term ending on a Saturday, Sunday, general holiday or a day equated with one moves to the next working day; a bezwaar runs six weeks.',
    'covers.contracts':
      'Consumer contracts by the Wet van Dam: after the first term a contract runs on indefinitely and can be cancelled any time with at most a month’s notice.',
    'covers.banks':
      'Bank statements: ING (CSV), ABN AMRO (TAB and MT940), Rabobank (CSV); CAMT.053 of every bank. Bank links through Enable Banking list Dutch banks.',
    'covers.search': 'Search reads Dutch: “aanslagen” finds an “aanslag”.',
    'covers.data':
      'Dutch categories, merchants, fees, task templates, case steps, emergency first steps and how long to keep papers.',
    'gaps.title': 'Not yet',
    'gaps.tax':
      'Dutch income tax: the tax pages answer that no tax system applies to this household until the Dutch tax module arrives.',
    'gaps.more':
      'Dutch payslips, allowances (toeslagen), health insurance, rent and dunning law, PostNL tracking, and a Dutch interface.',
    'verify.title': 'To verify',
    'verify.body':
      'Every Dutch value (holidays, bank layouts, legal terms) cites its source and is marked “to verify” until a second reviewer has checked it.',
  },
  eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})

// The disclaimer in Dutch, shown next to the interface's language: the pack's legal language.
export const DISCLAIMER_NL =
  'lifeholder helpt u de administratie van uw eigen huishouden bij te houden. Het is geen belasting-, juridisch of financieel advies en geen adviseur heeft gecontroleerd wat het toont. Nederlandse waarden met „te controleren” zijn nog niet door een tweede beoordelaar gecontroleerd. Raadpleeg de officiële bronnen (Belastingdienst, Rijksoverheid) voordat u iets doet.'
