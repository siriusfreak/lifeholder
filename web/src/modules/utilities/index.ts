import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { UTILITIES_DECISION_KINDS } from './kinds.ts'

// Every lifeholder.utilities.v1 query (by name: the manifest is in the main bundle).
const utilitiesRpcKey = serviceKey('lifeholder.utilities.v1.UtilityService')

// «Коммуналка» (ARCHITECTURE.md §9.60): meter readings, the Abschlag check and the Preisgarantie end.
export default defineModule({
  id: 'utilities',
  requires: ['utilities'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'bolt',
  hub: 'obligations',
  order: 30,
  path: '/obligations/utilities',
  scope: 'household',
  routes: [
    {
      path: 'obligations/utilities',
      lazy: async () => ({ Component: (await import('./UtilitiesPage.tsx')).UtilitiesPage }),
    },
  ],
  // Contract and reading changes, the run's Abschläge and new bills (documents).
  eventKinds: {
    'utilities.*': [utilitiesRpcKey],
    'document.extracted': [utilitiesRpcKey],
  },
  // How the decision queue and the page's «Предложения агента» show this module's plans.
  decisionKinds: UTILITIES_DECISION_KINDS,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.utilities': 'Коммунальные',
      'job.utilities.letter': 'Коммунальные: разбор письма поставщика',
    },
    en: {
      'area.utilities': 'Utilities',
      'job.utilities.letter': 'Utilities: read a supplier letter',
    },
  }),
})
