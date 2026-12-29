import { svcKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { ActionsService } from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { HomeService } from '../../gen/lifeholder/home/v1/home_pb.ts'
import { messages } from './i18n.ts'

// «Помощник → Поручения · Журнал» (agents/agent-hub.html; owner decision fe-history_ui: the journal
// is a tab of the hub, filtered by actor). The caller's own agent sessions of the week with what
// their plans did, and every decided plan with its revert and report. «Чат» is the chat module's.
export default defineModule({
  id: 'agents',
  requires: ['agent'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'spark',
  hub: 'assistant',
  order: 20,
  path: '/assistant/sessions',
  scope: 'private',
  tabs: [
    { id: 'sessions', labelKey: 'tab.sessions', path: '/assistant/sessions', order: 20 },
    { id: 'journal', labelKey: 'tab.journal', path: '/assistant/journal', order: 30 },
    // «Система → Агенты» (agents/system-agents.html): Автономия, Подключения (MCP tokens with
    // their scopes, mode and masking), Инструкции, Расписания, Журнал вызовов.
    { id: 'system', labelKey: 'tab.system', path: '/system/agents', hub: 'system', order: 60 },
  ],
  routes: [
    {
      path: 'assistant/sessions',
      lazy: async () => ({ Component: (await import('./SessionsPage.tsx')).SessionsPage }),
    },
    {
      path: 'system/agents',
      lazy: async () => ({
        Component: (await import('./SystemAgentsPage.tsx')).SystemAgentsLayout,
      }),
      children: [
        {
          index: true,
          lazy: async () => ({
            Component: (await import('./SystemAgentsPage.tsx')).ConnectionsTab,
          }),
        },
        {
          path: 'autonomy',
          lazy: async () => ({ Component: (await import('./AutonomyTab.tsx')).AutonomyTab }),
        },
        {
          path: 'calls',
          lazy: async () => ({ Component: (await import('./CallsTab.tsx')).CallsTab }),
        },
        {
          path: 'instructions',
          lazy: async () => ({
            Component: (await import('./InstructionsTab.tsx')).InstructionsTab,
          }),
        },
        {
          path: 'schedules',
          lazy: async () => ({ Component: (await import('./SchedulesTab.tsx')).SchedulesTab }),
        },
      ],
    },
    {
      path: 'assistant/journal',
      lazy: async () => ({ Component: (await import('./JournalPage.tsx')).JournalPage }),
    },
  ],
  eventKinds: {
    'actions.*': [svcKey(ActionsService), svcKey(HomeService)],
    'agent.*': [svcKey(HomeService)],
  },
})
