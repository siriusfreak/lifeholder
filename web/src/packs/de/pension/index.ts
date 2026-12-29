import { serviceKey } from '../../../api/rpcKeys.ts'
import { defineModule } from '../../../app/module.ts'
import { defineMessages } from '../../../i18n/messages.ts'
import { messages } from './i18n.ts'

// Every lifeholder.pension.v1 query, by service name: the manifest is in the main bundle, the
// generated code belongs to the page.
const pensionKeys = { all: serviceKey('lifeholder.pension.v1.PensionService') }

// «План и капитал → Пенсия»: the caller's own statutory pension, DRV letters, products and the
// Rentenlücke (private: no Мои / Общие / Все).

export default defineModule({
  id: 'pension',
  requires: ['pension'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'hourglass',
  hub: 'plan',
  order: 50,
  path: '/plan/pension',
  scope: 'household',
  routes: [
    {
      path: 'plan/pension',
      lazy: async () => ({ Component: (await import('./PensionPage.tsx')).PensionPage }),
    },
  ],
  // The run's own changes come as pension.*; a payslip changes the projection and the gap check.
  eventKinds: { 'pension.*': [pensionKeys.all], 'payroll.payslip_imported': [pensionKeys.all] },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.pension': 'Пенсия' },
    en: { 'area.pension': 'Pension' },
  }),
})
