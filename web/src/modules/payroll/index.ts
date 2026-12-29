import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { navMessages } from './navI18n.ts'

// Every lifeholder.payroll.v1 query, by service name: the manifest is in the main bundle, the
// generated code belongs to the page.
const payrollKeys = { all: serviceKey('lifeholder.payroll.v1.PayrollService') }

// «План и капитал → Доходы»: the payslips by month, net and gross, the year's totals per person,
// the payslip notices from mail and the salary credits they match. Payslips are private to their
// person: the spouse sees one only when it is shared, so the page follows Мои / Общие / Все.
export default defineModule({
  id: 'payroll',
  requires: ['payroll'],
  messages: navMessages,
  navLabelKey: 'nav.title',
  icon: 'wallet',
  hub: 'plan',
  order: 55,
  path: '/plan/income',
  scope: 'scoped',
  routes: [
    {
      path: 'plan/income',
      lazy: async () => ({ Component: (await import('./IncomePage.tsx')).IncomePage }),
    },
  ],
  // Payslips follow their document's visibility and deletion; payroll.* is the module's own.
  eventKinds: {
    'payroll.*': [payrollKeys.all],
    'document.updated': [payrollKeys.all],
    'document.deleted': [payrollKeys.all],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.payroll': 'Зарплата',
      'job.payroll.parse': 'Зарплата: распознавание расчётного листа',
    },
    en: {
      'area.payroll': 'Payroll',
      'job.payroll.parse': 'Payroll: read a payslip',
    },
  }),
})
