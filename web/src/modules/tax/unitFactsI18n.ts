import { defineMessages } from '../../i18n/messages.ts'

// Texts of the card «Partners' figures» (UnitFactsCard.tsx, ADR 0006 §5): who of the year's tax unit
// shares the totals of their private accounts.
export const ufMessages = defineMessages({
  en: {
    'uf.title': 'Partners’ figures · {year}',
    'uf.needed':
      'For {year} the tax system needs every member’s totals ({facts}). Each of you decides for yourself. Only totals of your private accounts are shared, never account numbers, names or bookings; joint accounts count anyway.',
    'uf.notNeeded':
      'The {year} tax system needs no member’s private figures: nothing is shared, whatever you choose here. Your choice applies once a year needs them.',
    'uf.shares': 'shares',
    'uf.notShared': 'does not share',
    'uf.me': '{name} (you)',
    'uf.computed': 'totals of {date}',
    'uf.share': 'Share my totals',
    'uf.stop': 'Stop sharing',
    'uf.stopHint': 'Stopping deletes the totals you shared at once.',
    'uf.error': 'Not saved: {reason}',
  },
  lazy: import.meta.glob('./unitFactsI18n.[a-z][a-z].ts', { import: 'default' }),
})
