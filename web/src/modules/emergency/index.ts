import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { useEmergencyNav } from './nav.ts'

const EMERGENCY = 'lifeholder.emergency.v1.EmergencyService'
// Every query of the service, and the candidates alone (the registers change them).
const all = serviceKey(EMERGENCY)
const candidates = [
  'connect-query',
  { serviceName: EMERGENCY, methodName: 'ListEmergencyCandidates' },
]

// «Папка ЧП» (Notfallordner, ARCHITECTURE.md §9.39): marked items, the dead-man switch, the
// printable binder in ru/en/de.
export default defineModule({
  id: 'emergency',
  requires: ['emergency'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'shield',
  hub: 'papers',
  order: 50,
  path: '/papers/emergency',
  scope: 'household',
  tabs: [{ id: 'emergency', labelKey: 'nav.tab', path: '/papers/emergency' }],
  routes: [
    {
      path: 'papers/emergency',
      lazy: async () => ({ Component: (await import('./EmergencyPage.tsx')).EmergencyPage }),
    },
  ],
  // emergency.* (updated, released, relocked); registers changing alter the candidates.
  eventKinds: {
    'emergency.*': [all],
    'subscription.*': [candidates],
    'document.*': [candidates],
  },
  useNavCount: useEmergencyNav,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.emergency': 'Папка ЧП' },
    en: { 'area.emergency': 'Emergency binder' },
  }),
})
