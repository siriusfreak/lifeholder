import { defineMessages } from '../../../i18n/messages.ts'

// Bank feed guard. German legal terms (Lastschrift, §675x BGB) stay German (§9.8).
export const healthMessages = defineMessages({
  en: {
    'health.ok': 'feed OK',
    'health.okHint': 'The bank balance matches the stored bookings and the sync is fresh.',
    'health.drift': 'differs by {amount}',
    'health.driftHint':
      'The bank reports {reported}, the bookings add up to {computed}. The bank probably left a booking out, or one was stored twice.',
    'health.stale': 'not synced since {date}',
    'health.staleHint':
      'No successful sync for more than 72 hours although the bank consent is active.',
    'health.gap': 'no bookings since {date}',
    'health.gapHint': 'No bookings for {n} days — much longer than usual on this account.',
    'health.duplicates': 'possible duplicates: {n}',
    'health.duplicatesHint': 'Check them under Review: one booking may have been stored twice.',
    'health.accept': 'Accept balance',
    'health.acceptHint': 'Take the bank balance as correct: the difference is understood.',
    'health.failed': 'That did not work: {reason}',
    'debit.title': 'Debits to check',
    'debit.hint':
      'A Lastschrift from a new creditor or well above the usual amount. Under a mandate the bank refunds it within 8 weeks (§675x BGB), without one within 13 months.',
    'debit.reason.new_creditor': 'new creditor',
    'debit.reason.new_mandate': 'new mandate',
    'debit.reason.amount_jump': 'above usual (usually {median})',
    'debit.returnBy': 'refund until {date}',
    'debit.returnByHint': 'The last day to ask the bank for a refund.',
    'debit.overdue': 'refund period ended {date}',
    'debit.ok': 'Looks fine',
    'debit.open': 'Booking',
    'debit.shared': 'joint account',
  },
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})
