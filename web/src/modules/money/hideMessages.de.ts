import type { LocaleMessages } from '../../i18n/messages.ts'
import type { hideMessages } from './hideMessages.ts'

// German of hideMessages (hideMessages.ts), loaded when German is first used.
export default {
  'hide.title': 'Sichtbarkeit',
  'hide.button': 'Vor {gen} verbergen',
  'hide.rule': '«{who}» immer verbergen',
  'hide.hint':
    '{name} sieht weder die Buchung noch ihre Kategorie noch ihren Betrag in den gemeinsamen Summen. Der Kontostand bleibt.',
  'hide.ruleHint':
    'Die Regel gehört Ihnen: {name} sieht sie weder noch genehmigt sie. Frühere und neue Buchungen werden verborgen.',
  'hide.hidden': 'Vor {gen} verborgen',
  'hide.hiddenRule': 'Durch eine Regel vor {gen} verborgen',
  'hide.hiddenSub': 'Nur Sie sehen sie: {name} sieht diese Buchung nirgends in der App.',
  'hide.show': 'Wieder zeigen',
  'hide.chip': 'vor {gen} verborgen',
  'hide.done': 'Buchung vor {gen} verborgen',
  'hide.shown': 'Buchung wieder für beide sichtbar',
  'hide.ruleDone': 'Regel erstellt, verborgene Buchungen: {n}',
  'hide.intermediary':
    'Das ist eine Zahlung über einen Vermittler (PayPal, Klarna…): eine Regel würde alle verbergen. Verbergen Sie diese Buchung einzeln.',
  'hide.failed': 'Das hat nicht geklappt: {reason}',
  'rules.title': 'Vor {gen} verborgen',
  'rules.lead':
    'Ihre Regeln: Buchungen geteilter Konten an diese Empfänger sehen nur Sie. {name} sieht weder die Buchungen noch die Regeln.',
  'rules.empty':
    'Keine Regeln. Verbergen Sie einen Empfänger in der Karte einer Buchung: «Immer verbergen …».',
  'rules.count': '{n} Buchungen verborgen',
  'rules.field.merchant': 'Händler',
  'rules.field.counterparty': 'Empfänger',
  'rules.field.iban': 'IBAN',
  'rules.op.contains': 'enthält',
  'rules.remove': 'Entfernen',
  'rules.removeLabel': 'Die Regel «{label}» entfernen',
  'rules.removeTitle': 'Die Regel entfernen?',
  'rules.removeMessage': '{name} sieht die von ihr verborgenen Buchungen ({n}) wieder.',
  'rules.removed': 'Regel entfernt, wieder sichtbare Buchungen: {n}',
  'hide.from': 'Verbergen vor',
  'hide.hintMany':
    'Sieht weder die Buchung noch ihre Kategorie noch ihren Betrag in den gemeinsamen Summen: {name}. Der Kontostand bleibt.',
  'hide.hintSome': 'Die anderen sehen sie als Ihre private Buchung.',
  'hide.hiddenSubAll':
    'Nur Sie sehen sie: die anderen Mitglieder sehen diese Buchung nirgends in der App.',
  'hide.hiddenSubSome':
    'Verborgen vor: {name}. Die anderen sehen sie als Ihre private Buchung, ohne diese Markierung.',
  'hide.shownAll': 'Buchung wieder für alle sichtbar',
  'hide.noneChosen': 'Wählen Sie, vor wem sie verborgen wird.',
} satisfies LocaleMessages<typeof hideMessages>
