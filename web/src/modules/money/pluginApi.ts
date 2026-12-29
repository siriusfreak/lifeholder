// The port a plugin's web folder reaches money through (app/moduleBoundaries.ts isPluginPort):
// what the enablebanking plugin's Settings card uses of the bank linking that money keeps (the
// connections, consent states, the picker and its texts). Only this file; the rest of money is
// money's own.
export { BankConnect, RenewButton, useBankStatus } from './bank.tsx'
export {
  connectionStatus,
  consentTone,
  daysUntil,
  invalidateFinance,
  visibleBankConnections,
} from './financeApi.ts'
export { messages } from './i18n.ts'
export { ConsentChip, useErrorText } from './shared.tsx'
