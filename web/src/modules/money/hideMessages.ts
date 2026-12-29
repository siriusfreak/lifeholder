import { memberName, otherMembers, useMe } from '../../app/me.ts'
import { HiddenBy, type Transaction } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages, type Locale } from '../../i18n/messages.ts'

// «Скрыть от …» (ARCHITECTURE.md §9.99): a booking of a shared account the owner hides from the
// other members, or from some of them (ADR 0008 §3), and the owner's own hiding rules. {name} is
// the other member as written (several: listed, «Борис и Вера»), {gen} the same in the genitive in
// Russian («от Бориса и Веры»), unchanged in English. The *Many / *All / *Some keys are for a
// household of more than two, where a verb cannot agree with one name; a household of two reads
// exactly the texts it read before.
export const hideMessages = defineMessages({
  en: {
    'hide.title': 'Visibility',
    'hide.button': 'Hide from {gen}',
    'hide.rule': 'Always hide «{who}»',
    'hide.hint':
      '{name} will not see the transaction, its category or its amount in shared totals. The account balance stays.',
    'hide.ruleHint':
      'The rule is yours: {name} neither sees nor approves it. Past and new transactions are hidden.',
    'hide.hidden': 'Hidden from {gen}',
    'hide.hiddenRule': 'Hidden from {gen} by a rule',
    'hide.hiddenSub': 'Only you see it: {name} does not see this transaction anywhere in the app.',
    'hide.show': 'Show again',
    'hide.chip': 'hidden from {gen}',
    'hide.done': 'Transaction hidden from {gen}',
    'hide.shown': 'Transaction visible to both again',
    'hide.ruleDone': 'Rule created, transactions hidden: {n}',
    'hide.intermediary':
      'This is a payment through an intermediary (PayPal, Klarna…): a rule would hide all of them. Hide this transaction on its own.',
    'hide.failed': 'That did not work: {reason}',
    'rules.title': 'Hidden from {gen}',
    'rules.lead':
      'Your rules: shared-account transactions to these payees are visible only to you. {name} sees neither the transactions nor the rules.',
    'rules.empty': 'No rules. Hide a payee from a transaction’s card: «Always hide …».',
    'rules.count': '{n} transactions hidden',
    'rules.field.merchant': 'merchant',
    'rules.field.counterparty': 'payee',
    'rules.field.iban': 'IBAN',
    'rules.op.contains': 'contains',
    'rules.remove': 'Remove',
    'rules.removeLabel': 'Remove the rule «{label}»',
    'rules.removeTitle': 'Remove the rule?',
    'rules.removeMessage': '{name} will see the transactions it hid ({n}) again.',
    'rules.removed': 'Rule removed, transactions visible again: {n}',
    'hide.from': 'Hide from',
    'hide.hintMany':
      'Will not see the transaction, its category or its amount in shared totals: {name}. The account balance stays.',
    'hide.hintSome': 'The others will see it as your private transaction.',
    'hide.hiddenSubAll':
      'Only you see it: the other members do not see this transaction anywhere in the app.',
    'hide.hiddenSubSome':
      'Hidden from: {name}. The others see it as your private transaction, without this mark.',
    'hide.shownAll': 'Transaction visible to everyone again',
    'hide.noneChosen': 'Choose whom to hide it from.',
  },
  lazy: import.meta.glob('./hideMessages.[a-z][a-z].ts', { import: 'default' }),
})

const HUSHING = 'гкхжшщч'
const CYRILLIC_CONSONANT = /[бвгджзклмнпрстфхцчшщ]$/i

// genitiveRu puts a Russian first name in the genitive («Инга» → «Инги», «Анна» → «Анны»,
// «Мария» → «Марии», «Андрей» → «Андрея», «Иван» → «Ивана»); anything else stays as it is.
export function genitiveRu(name: string): string {
  const first = name.trim().split(/\s+/)[0] ?? ''
  if (!/^[А-ЯЁа-яё-]+$/.test(first) || first.length < 2) return name.trim()
  const last = first.slice(-1)
  const stem = first.slice(0, -1)
  const before = stem.slice(-1).toLowerCase()
  switch (last.toLowerCase()) {
    case 'а':
      return stem + (HUSHING.includes(before) ? 'и' : 'ы')
    case 'я':
      return stem + 'и'
    case 'й':
    case 'ь':
      return stem + 'я'
  }
  return CYRILLIC_CONSONANT.test(first) ? first + 'а' : first
}

// A member as the hiding texts name them: {name}, and {gen} in the genitive in Russian.
export type HideMember = { id: string; name: string; gen: string }

// Names as one phrase of a sentence: «Борис и Вера», «Bob and Vera»; one name stays as it is.
export function joinNames(names: readonly string[], locale: Locale): string {
  return new Intl.ListFormat(locale, { style: 'long', type: 'conjunction' }).format(names)
}

// useOtherMembers are the members a booking can be hidden from, in member order; empty while the
// profile loads or in a household of one (nothing to hide from).
export function useOtherMembers(): readonly HideMember[] {
  const me = useMe()
  const { locale } = useLocale()
  return otherMembers(me.data).map((m) => {
    const name = memberName(m)
    return { id: m.id, name, gen: locale === 'ru' ? genitiveRu(name) : name }
  })
}

// namesOf is a list of members as one {name} and one {gen}.
export function namesOf(
  members: readonly HideMember[],
  locale: Locale,
): { name: string; gen: string } {
  return {
    name: joinNames(
      members.map((m) => m.name),
      locale,
    ),
    gen: joinNames(
      members.map((m) => m.gen),
      locale,
    ),
  }
}

// useSpouse is everyone else as the hiding texts name them: the other member in a household of
// two, all the others in a larger one; undefined while the profile loads or in a household of one.
export function useSpouse(): { name: string; gen: string } | undefined {
  const others = useOtherMembers()
  const { locale } = useLocale()
  if (others.length === 0) return undefined
  return namesOf(others, locale)
}

// hiddenFromMembers are the members a hidden booking is hidden from: its list (ADR 0008 §3), else
// every other member.
export function hiddenFromMembers(
  others: readonly HideMember[],
  tx: Pick<Transaction, 'hiddenFrom'>,
): readonly HideMember[] {
  const listed = others.filter((m) => tx.hiddenFrom.includes(m.id))
  return listed.length > 0 ? listed : others
}

// useHiddenLabel is the list's and the drawer's mark of a hidden booking («скрыто от Анны»), ""
// for any other booking. Only the owner receives the mark.
export function useHiddenLabel(): (tx: Pick<Transaction, 'hiddenBy' | 'hiddenFrom'>) => string {
  const t = useT(hideMessages)
  const others = useOtherMembers()
  const { locale } = useLocale()
  return (tx) =>
    others.length > 0 && tx.hiddenBy !== undefined && tx.hiddenBy !== HiddenBy.UNSPECIFIED
      ? t('hide.chip', { gen: namesOf(hiddenFromMembers(others, tx), locale).gen })
      : ''
}
