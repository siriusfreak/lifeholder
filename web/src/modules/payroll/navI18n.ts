import { defineMessages } from '../../i18n/messages.ts'

// «Доходы»: the payslips, wages and salary credits (owner decision: payroll leaves the documents'
// filter for a tab of «План и капитал»). The manifest is in the main bundle: only the tab's name
// here, the page's strings are in i18n.ts.
export const navMessages = defineMessages({
  en: { 'nav.title': 'Income' },
  // Every locale in the main bundle: the shell shows these before any page loads.
  eager: import.meta.glob('./navI18n.[a-z][a-z].ts', { eager: true, import: 'default' }),
})
