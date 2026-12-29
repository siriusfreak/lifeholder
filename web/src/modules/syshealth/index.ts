import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// The service's queries by name: the manifest is in the main bundle, the generated code is not.
const syshealthRpcKey = serviceKey('lifeholder.syshealth.v1.SourceHealthService')

// «Источники» (ARCHITECTURE.md §9.58): the one view of the sources' health — failing sources and
// jobs, last successes, what to do, LLM spend. Other pages link to one source with sourceLink().
export default defineModule({
  id: 'syshealth',
  requires: ['syshealth'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'pulse',
  hub: 'system',
  order: 20,
  path: '/system/sources',
  scope: 'household',
  tabs: [{ id: 'sources', labelKey: 'hub.tab', path: '/system/sources' }],
  routes: [
    {
      path: 'system/sources',
      lazy: async () => ({ Component: (await import('./SyshealthPage.tsx')).SyshealthPage }),
    },
  ],
  // The scan's changes come as syshealth.*; a bank sync changes the bank source.
  eventKinds: {
    'syshealth.*': [syshealthRpcKey],
    'finance.account_updated': [syshealthRpcKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.syshealth': 'Источники' },
    en: { 'area.syshealth': 'Sources' },
  }),
})
