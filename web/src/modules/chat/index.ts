import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'

export default defineModule({
  id: 'chat',
  requires: ['agent'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'chat',
  hub: 'assistant',
  order: 10,
  path: '/assistant',
  scope: 'private',
  // Only /assistant itself: the hub's other tabs live below it.
  tabs: [
    { id: 'chat', labelKey: 'nav.title', path: '/assistant', end: true, count: true, order: 10 },
  ],
  routes: [
    {
      path: 'assistant',
      lazy: async () => ({ Component: (await import('./ChatPage.tsx')).ChatPage }),
    },
  ],
  // agent.session_updated: a turn finished (another tab) or approved web results arrived.
  eventKinds: { 'agent.*': [serviceKey('lifeholder.agent.v1.ChatService')] },
})
