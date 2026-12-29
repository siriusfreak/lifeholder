import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'
import { documentsRpcKey } from './keys.ts'
import { useUnparsedCount } from './navCount.ts'

// «Входящие → Не распознано / дубли» (PLAN §2.2): the scans that look like one paper (duplex
// pairs, merged here) and the caller's files whose reading failed (read again here). Documents and
// their pages stay in «Бумаги и дела»; this tab only lists what needs a hand.
export default defineModule({
  id: 'unparsed',
  requires: ['documents'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'alert',
  hub: 'inbox',
  order: 30,
  path: '/inbox/unparsed',
  // The caller's own files only.
  scope: 'private',
  tabs: [{ id: 'unparsed', labelKey: 'hub.tab', path: '/inbox/unparsed', count: true }],
  routes: [
    {
      path: 'inbox/unparsed',
      lazy: async () => ({ Component: (await import('./UnparsedPage.tsx')).UnparsedPage }),
    },
  ],
  eventKinds: {
    'document.*': [documentsRpcKey],
  },
  useNavCount: useUnparsedCount,
})
