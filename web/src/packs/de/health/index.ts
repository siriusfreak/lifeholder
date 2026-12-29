import { serviceKey } from '../../../api/rpcKeys.ts'
import { defineModule } from '../../../app/module.ts'
import { defineMessages } from '../../../i18n/messages.ts'
import { messages } from './i18n.ts'

// The overview's queries, by name: the manifest is in the main bundle, the generated code is not.
const healthKey = serviceKey('lifeholder.health.v1.HealthService')

// «Здоровье»: the caller's Krankenkasse, private to them — the header shows «Только мои».
export default defineModule({
  id: 'health',
  requires: ['health'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'heart',
  hub: 'papers',
  order: 60,
  path: '/papers/health',
  scope: 'private',
  routes: [
    {
      path: 'papers/health',
      lazy: async () => ({ Component: (await import('./HealthPage.tsx')).HealthPage }),
    },
  ],
  // A new payslip changes the Zusatzbeitrag; the check's own changes come as health.*.
  eventKinds: { 'health.*': [healthKey], 'payroll.payslip_imported': [healthKey] },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.health': 'Здоровье' },
    en: { 'area.health': 'Health' },
  }),
})
