import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'
import { cashKeys } from './keys.ts'

const CASH = serviceKey('lifeholder.cash.v1.CashService')

// «Наличные» (ARCHITECTURE.md §9.48): cash spending in a few taps from «＋ Добавить» on any page
// (?add=cash, QuickAddSheet), the wallets on Деньги → Счета (CashWallets), fed by ATM withdrawals.
export default defineModule({
  id: 'cash',
  requires: ['cash'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'cash',
  hub: 'money',
  order: 41,
  path: '/money/accounts',
  scope: 'household',
  // The wallets are a part of Счета, the entry a sheet: no page of its own.
  tabs: [],
  routes: [
    {
      // The old page: its wallets are on Счета, and ?new=1 (the home-screen shortcut) opens the sheet.
      path: 'money/cash',
      lazy: async () => ({ Component: (await import('./CashMoved.tsx')).CashMoved }),
    },
  ],
  sheets: {
    cash: {
      load: () => import('./QuickAddSheet.tsx'),
      params: ['mode', 'wallet', 'receipt'],
    },
  },
  // Entries are bookings: finance's events (imports, categories, pairs, receipt verdicts) refresh it.
  eventKinds: {
    'finance.*': [cashKeys.all, CASH],
    'document.*': [cashKeys.all, CASH],
  },
})
