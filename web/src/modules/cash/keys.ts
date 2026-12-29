import type { QueryClient } from '@tanstack/react-query'
import { invalidateFinance } from '../money/keys.ts'

// Every key starts with 'cash'; finance.* events (entries are bookings) refresh them too. Kept
// apart from api.ts: the manifest (main bundle) imports them without the generated code.
export const cashKeys = {
  all: ['cash'] as const,
  overview: ['cash', 'overview'] as const,
  entries: (walletId: string) => ['cash', 'entries', walletId] as const,
  withdrawals: ['cash', 'withdrawals'] as const,
  categories: ['cash', 'categories'] as const,
}

// invalidateCash refetches what a cash edit changes: the REST keys above and, through
// invalidateFinance, cash.v1 (the wallets and the sheet's «осталось»), the bookings and Анализ.
// The finance.* event does the same for edits from elsewhere; this covers the person's own edit
// while the event stream is down, and the offline queue's flush.
export function invalidateCash(qc: QueryClient): Promise<void> {
  return Promise.all([
    qc.invalidateQueries({ queryKey: cashKeys.all }),
    invalidateFinance(qc),
  ]).then(() => undefined)
}
