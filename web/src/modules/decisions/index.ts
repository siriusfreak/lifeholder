import { svcKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { ActionsService } from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { CommentService } from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { HomeService } from '../../gen/lifeholder/home/v1/home_pb.ts'
import { documentsRpcKey } from '../documents/keys.ts'
import { healthKeys } from '../money/keys.ts'
import { pipelinesKeys } from '../pipelines/keys.ts'
import { messages } from './i18n.ts'
import { useDecisionsCount } from './navCount.ts'

// Главная «Нужно решить» (AGENT-FIRST §5а, PLAN §2.2: Главная = the decision queue + «Состояние»;
// it replaces the overview and «Сегодня», whose cards moved here or to their hubs). «/» for
// everyone. The queue and the brief refresh on the actions.* events; the people's rows on their
// modules' events, even when those manifests are not loaded.
export default defineModule({
  id: 'decisions',
  messages,
  navLabelKey: 'nav.title',
  icon: 'home',
  hub: 'home',
  order: 10,
  path: '/',
  scope: 'scoped',
  tabs: [{ id: 'queue', labelKey: 'hub.tab', path: '/', end: true, count: true }],
  routes: [
    {
      index: true,
      lazy: async () => ({ Component: (await import('./HomePage.tsx')).HomePage }),
    },
    // URL elicitation (AGENT-FIRST §3.5): the page an MCP plan's decide_url opens — one decision,
    // its server-built diff and the author's buttons, on a phone as well.
    {
      path: 'decide/:id',
      lazy: async () => ({ Component: (await import('./DecidePage.tsx')).DecidePage }),
    },
  ],
  eventKinds: {
    'actions.*': [svcKey(ActionsService), svcKey(HomeService)],
    'agent.*': [svcKey(HomeService)],
    'finance.*': [healthKeys.all, svcKey(HomeService)],
    'document.*': [documentsRpcKey],
    'comment.*': [svcKey(CommentService)],
    'pipeline.*': [pipelinesKeys.all],
  },
  useNavCount: useDecisionsCount,
})
