import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { networthKeys } from './keys.ts'

export default defineModule({
  id: 'networth',
  requires: ['networth'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'scale',
  hub: 'plan',
  order: 30,
  path: '/plan/networth',
  // The shell's Мои / Общие / Все picks the view (PLAN §3 stage 5: no switcher of its own).
  scope: 'scoped',
  routes: [
    {
      path: 'plan/networth',
      lazy: async () => ({ Component: (await import('./NetworthPage.tsx')).NetworthPage }),
    },
  ],
  // Bookings, balances and broker values change the net worth; the module's own changes and the
  // snapshot runs come as networth.*.
  eventKinds: {
    'networth.*': [networthKeys.all],
    'finance.*': [networthKeys.all],
    'invest.*': [networthKeys.all],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.networth': 'Капитал' },
    en: { 'area.networth': 'Net worth' },
  }),
})
