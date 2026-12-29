import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts), loaded when German is first used.
export default {
  'page.title': 'Diskussionen',
  'page.lead':
    'Fragen und Kommentare zu Zahlungen, Dokumenten und Verträgen. Geteilte Einträge besprechen Sie gemeinsam, private Notizen gehören nur Ihnen; sobald ein Eintrag wieder privat ist, sieht Ihr Partner seine Diskussion nicht mehr.',
  'page.law':
    'Ein Geschäft, das ein Ehegatte zur angemessenen Deckung des Lebensbedarfs der Familie abschließt, berechtigt und verpflichtet in der Regel beide, sofern sich aus den Umständen nichts anderes ergibt, und nicht, solange sie getrennt leben (§1357 Abs. 1, 3 BGB). Das ist Kontext, keine Rechtsberatung, aber „Was ist diese Abbuchung?“ klärt man am besten gemeinsam.',
  'filter.label': 'Anzeigen',
  'filter.all': 'Alle',
  'filter.forMe': 'Für mich',
  'filter.unread': 'Ungelesen',
  'filter.mine': 'Meine Fragen',
  loading: 'Wird geladen…',
  error: 'Konnte nicht geladen werden: {reason}',
  empty:
    'Noch keine Diskussionen. Öffnen Sie eine Zahlung, ein Dokument oder einen Vertrag und hinterlassen Sie einen Kommentar.',
  emptyFilter: 'Hier ist nichts.',
  you: 'Sie',
  partner: 'Ihr Partner',
  unread: 'neu: {n}',
  count: 'Kommentare: {n}',
  mentioned: 'Sie wurden erwähnt',
  'forMe.question': '{asker} fragt Sie',
  'forMe.review': '{asker} bittet Sie um Prüfung',
  'byMe.question': 'wartet auf {assignee}',
  'byMe.review': 'in Prüfung: {assignee}',
  resolved: 'geklärt',
  private: 'privat',
  'kind.transaction': 'Zahlung',
  'kind.document': 'Dokument',
  'kind.subscription': 'Vertrag',
  open: 'Öffnen',
} satisfies LocaleMessages<typeof messages>
