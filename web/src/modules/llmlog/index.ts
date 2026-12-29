import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'

// The service's queries by name: the manifest is in the main bundle, the generated code is not.
const llmlogRpcKey = serviceKey('lifeholder.llmlog.v1.LlmLogService')

// «Что видели модели» (ARCHITECTURE.md §9.62): the caller's own LLM call log and the per-class
// redaction switches (their only place).
export default defineModule({
  id: 'llmlog',
  requires: ['llmlog'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'shield',
  hub: 'system',
  order: 40,
  path: '/system/llm-log',
  scope: 'household',
  routes: [
    {
      path: 'system/llm-log',
      lazy: async () => ({ Component: (await import('./LlmLogPage.tsx')).LlmLogPage }),
    },
  ],
  // The log has no events of its own; a finished extraction or chat answer means new rows.
  eventKinds: {
    'document.extracted': [llmlogRpcKey],
    'mail.email_classified': [llmlogRpcKey],
  },
})
