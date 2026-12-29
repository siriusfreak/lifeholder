import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Versorgung',
  'decision.reading': 'Zählerstände',
  'decision.field.value': 'Stand',
  'decision.field.reading_kind': 'Art der Ablesung',
  'decision.field.source': 'Quelle',
  'decision.contract': 'Versorgungsverträge',
  'decision.switch': 'Anbieterwechsel',
  'decision.field.meter': 'Zähler',
  'decision.field.provider': 'Anbieter',
  'decision.field.supply_type': 'Versorgungsart',
  'decision.field.supply_from': 'Belieferung ab',
  'decision.field.supply_to': 'Belieferung bis',
  'decision.field.confirmed_on': 'Bestätigt',
  'decision.field.contract_number': 'Vertragsnummer',
  'decision.field.customer_number': 'Kundennummer',
  'decision.field.abschlag': 'Abschlag, €',
  'decision.field.bonus_amount': 'Bonus, €',
  'decision.field.bonus_due_on': 'Bonus fällig',
  'decision.field.from_contract': 'Alter Vertrag',
  'decision.field.via_contract': 'Grundversorgung dazwischen',
  'decision.field.to_contract': 'Neuer Vertrag',
  'decision.field.expected_start': 'Erwarteter Beginn',
  'decision.field.closed': 'Abgeschlossen',
} satisfies LocaleMessages<typeof messages>
