import type { TFunction } from '../../i18n/I18nProvider.tsx'
import { defineMessages, type MessageKey } from '../../i18n/messages.ts'
import type { RuleText } from './categoriesApi.ts'

// Strings of the category queue, the rule editor and «why this category» (roadmap #13). A
// dictionary of its own, next to the module's i18n.ts, which the receipt views also edit.
export const catMessages = defineMessages({
  en: {
    'cat.queue.title': 'Category check',
    'cat.queue.intro':
      'Transactions in review, without a category, or with a category the model was unsure of, grouped by merchant. One decision settles the whole group, optionally as a rule.',
    'cat.queue.counts': '{n} in all: {review} in review, {pending} not yet processed, {low} unsure',
    'cat.queue.low': 'Show the model’s unsure categories',
    'cat.queue.empty': 'Nothing to check.',
    'cat.queue.moreGroups': 'Show {n} more groups ({left} left)',
    'cat.queue.truncated': 'Only the latest transactions are shown; more appear as you go.',
    'cat.queue.loading': 'Loading…',
    'cat.queue.error': 'Could not load: {reason}',
    'cat.group.count': '{n} txns',
    'cat.group.review': 'in review: {n}',
    'cat.group.low': 'unsure: {n}',
    'cat.group.apply': 'Apply to all ({n})',
    'cat.group.makeRule': 'make it a rule',
    'cat.group.retro': 'also to matching transactions categorised already',
    'cat.group.shared': 'rule for the whole household',
    'cat.group.done': 'Done: {changed} changed, {skipped} skipped.',
    'cat.group.ruleDone': 'Rule saved; it changed {n} more.',
    'cat.group.suggested': 'A rule was suggested — enable it under Categories & rules.',
    'cat.group.more': '{left} more in this group — show {n}',
    'cat.group.failed': 'Failed: {reason}',
    'cat.reason.review': 'in review',
    'cat.reason.uncategorised': 'not yet processed',
    'cat.reason.low_confidence': 'unsure',
    'cat.choose': 'Category…',
    'cat.shared': 'shared',
    'cat.spouse': 'partner’s',
    'cat.field.merchant': 'merchant',
    'cat.field.counterparty': 'counterparty',
    'cat.field.purpose': 'purpose',
    'cat.field.iban': 'IBAN',
    'cat.field.creditor_id': 'creditor ID',
    'cat.field.any': 'no text',
    'cat.op.equals': 'equals',
    'cat.op.contains': 'contains',
    'cat.op.regex': 'regular expression',
    'cat.dir.any': 'any',
    'cat.dir.debit': 'spending',
    'cat.dir.credit': 'income',
    'cat.amountFrom': 'from €{n}',
    'cat.amountTo': 'up to €{n}',
    'cat.rule.newTitle': 'New rule',
    'cat.rule.editTitle': 'Edit rule',
    'cat.rule.name': 'Name (optional)',
    'cat.rule.field': 'Match on',
    'cat.rule.op': 'Condition',
    'cat.rule.value': 'Value',
    'cat.rule.min': 'Amount from, €',
    'cat.rule.max': 'Amount up to, €',
    'cat.rule.direction': 'Direction',
    'cat.rule.account': 'Account',
    'cat.rule.anyAccount': 'any account',
    'cat.rule.category': 'Category',
    'cat.rule.tag': 'Tax tag',
    'cat.rule.tagDefault': 'from the category',
    'cat.rule.shared': 'for the whole household (and your partner’s shared transactions)',
    'cat.rule.retro': 'also apply to transactions categorised already',
    'cat.rule.retroHint':
      'Categories chosen by hand and transfers between your own accounts are never changed.',
    'cat.rule.save': 'Save',
    'cat.rule.create': 'Add rule',
    'cat.rule.cancel': 'Cancel',
    'cat.rule.edit': 'Edit',
    'cat.rule.disable': 'Disable',
    'cat.rule.enable': 'Enable',
    'cat.rule.delete': 'Delete',
    'cat.rule.up': 'Up',
    'cat.rule.down': 'Down',
    'cat.rule.applyExisting': 'Apply to existing',
    'cat.rule.applied': 'Transactions changed: {n}',
    'cat.rule.appliedAt': 'applied {date}',
    'cat.rule.disabled': 'off',
    'cat.rule.order':
      'Rules are checked top to bottom; the first that matches sets the category. They run after transfers between your own accounts and before the built-in rules, the merchant directory and the LLM.',
    'cat.rule.created': 'Rule added.',
    'cat.rule.saved': 'Saved.',
    'cat.preview.title': 'What changes',
    'cat.preview.loading': 'Counting…',
    'cat.preview.summary':
      '{matches} match: {change} would change ({review} in review), {same} already so, {protected} left alone, {shadowed} taken by another rule.',
    'cat.preview.none': 'Nothing matches this rule.',
    'cat.outcome.change': 'changes',
    'cat.outcome.same': 'already so',
    'cat.outcome.protected': 'by hand or transfer',
    'cat.outcome.shadowed': 'other rule',
    'cat.outcome.other_owner': 'never a transfer',
    'cat.why.title': 'Why this category',
    'cat.why.none': 'No category yet.',
    'cat.why.rule': 'Rule: {rule}',
    'cat.why.ruleSpouse': 'Your partner’s shared rule: {rule}',
    'cat.why.ruleGone': 'The rule that decided this was deleted.',
    'cat.why.hard.own_iban':
      'Transfer to an own account: the counterparty IBAN is one of the account holder’s accounts.',
    'cat.why.hard.salary_code': 'The bank’s transaction code for salary (153/154).',
    'cat.why.hard.cash_code': 'The bank’s transaction code for a cash withdrawal (083).',
    'cat.why.hard.fee_code': 'The bank’s transaction code for a bank fee (805).',
    'cat.why.hard.keyword': 'Built-in rule: the text contains “{word}”.',
    'cat.why.hard.union': 'Union fee, by the payee’s name.',
    'cat.why.hard.card_settlement': 'Settlement of a credit card that is not connected.',
    'cat.why.hard.generic': 'Built-in rule.',
    'cat.why.merchant.user': 'Merchant “{m}”: you categorised it like this before.',
    'cat.why.merchant.llm': 'Merchant “{m}”: the model answered for it confidently before.',
    'cat.why.merchant.directory': 'Merchant “{m}”: built-in directory.',
    'cat.why.merchant.generic': 'Merchant “{m}”.',
    'cat.why.knn': 'Similar transactions categorised by you or by rules.',
    'cat.why.llm': 'Answer of the model {model}.',
    'cat.why.confidence': 'Confidence {pct}%.',
    'cat.why.user': 'You chose it by hand.',
    'cat.why.userOther': 'Chosen by hand by your partner.',
    'cat.why.pair': 'Transfer between your own accounts: paired with “{account}”.',
    'cat.why.story':
      'Part of a story: a reimbursement or a transfer paid back. Rules leave this category alone; you can change it by hand.',
    'cat.why.split':
      'The purchase is split into parts; the largest part’s category is shown. Rules never change a split purchase.',
    'cat.why.override.internal': 'Marked as a transfer by hand.',
    'cat.why.override.spending': 'Marked as spending by hand.',
    'cat.why.review': 'The model is unsure — the transaction waits for review.',
    'cat.why.suggested': 'Guess: {category}.',
    'cat.why.last': 'Your last change: {from} → {to}, {date}.',
    'cat.why.lastNone': 'no category',
    'cat.why.nowRule': 'The rule {rule} → {category} would match now.',
    'cat.why.rules': 'Rules →',
    'cat.why.error': 'Could not load the explanation.',
  },
  lazy: import.meta.glob('./categoriesI18n.[a-z][a-z].ts', { import: 'default' }),
})

export type CatKey = MessageKey<typeof catMessages>
export type CT = TFunction<CatKey>

// A rule's conditions as one line: «назначение регулярное выражение /…/ · 5–20 € · расход · Giro».
export function ruleSummary(r: RuleText, t: CT): string {
  const parts: string[] = []
  if (r.field !== 'any') {
    const v = r.op === 'regex' ? `/${r.value}/` : `«${r.value}»`
    parts.push(`${t(`cat.field.${r.field}`)} ${t(`cat.op.${r.op}`)} ${v}`)
  }
  if (r.amount_min && r.amount_max) parts.push(`${r.amount_min}–${r.amount_max} €`)
  else if (r.amount_min) parts.push(t('cat.amountFrom', { n: r.amount_min }))
  else if (r.amount_max) parts.push(t('cat.amountTo', { n: r.amount_max }))
  if (r.direction && r.direction !== 'any') parts.push(t(`cat.dir.${r.direction}`))
  if (r.account_name) parts.push(r.account_name)
  return parts.join(' · ')
}
