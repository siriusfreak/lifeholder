import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { useCommentsCount } from './navCount.ts'

const comments = serviceKey('lifeholder.comments.v1.CommentService')

// «Обсуждения» (ARCHITECTURE.md §9.63): comments, «спросить супруга» and review assignment on
// bookings, documents and contracts. The panel itself lives in components/comments and is hooked
// into the transaction drawer, the document page and the contract drawer.
export default defineModule({
  id: 'comments',
  requires: ['comments'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'chat',
  hub: 'home',
  order: 30,
  path: '/comments',
  scope: 'household',
  // Its tab counts the threads waiting for the viewer; Home's queue already lists the ones addressed
  // to them, so they stay off Главная's badge (which counts that queue).
  tabs: [{ id: 'comments', labelKey: 'nav.title', path: '/comments', count: true, rollup: false }],
  routes: [
    {
      path: 'comments',
      lazy: async () => ({ Component: (await import('./CommentsPage.tsx')).CommentsPage }),
    },
  ],
  // A record shared or unshared changes which threads the viewer sees.
  eventKinds: {
    'comment.*': [comments],
    'finance.account_updated': [comments],
    'document.updated': [comments],
    'subscription.updated': [comments],
  },
  useNavCount: useCommentsCount,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.comments': 'Комментарии' },
    en: { 'area.comments': 'Comments' },
  }),
})
