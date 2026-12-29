import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { useDueSoonCount } from './navCount.ts'
import { tasksKeys } from './queries.ts'

// The cases' queries, by name: the manifest is in the main bundle, the generated code is not.
const casesKey = serviceKey('lifeholder.cases.v1.CasesService')

// «Бумаги и дела → Дела и сроки» (papers/tasks.html, PLAN §2.2): tasks, the deadlines of the other
// modules and cases (Vorgänge, §9.44) in one list; the old «Задачи», «Сроки» and «Дела» pages
// redirect here (app/legacy.ts).
export default defineModule({
  id: 'tasks',
  requires: ['tasks'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'check',
  hub: 'papers',
  order: 30,
  path: '/papers/tasks',
  scope: 'scoped',
  tabs: [{ id: 'tasks', labelKey: 'nav.title', path: '/papers/tasks', count: true }],
  routes: [
    {
      path: 'papers/tasks',
      lazy: async () => ({ Component: (await import('./TasksPage.tsx')).TasksPage }),
    },
  ],
  // Every TaskService query follows every event: the deadlines read tasks, subscriptions and tax,
  // and Home's queue shows the caller's deadlines and tasks. A case's timeline shows documents,
  // payments and tasks, so those change it too.
  eventKinds: {
    '*': [tasksKeys.all],
    'case.*': [casesKey],
    'document.*': [casesKey],
    'task.*': [casesKey],
  },
  useNavCount: useDueSoonCount,
  // «⚙ Настроить» on this tab: the template pack of recurring tasks.
  configure: {
    load: () => import('./ConfigureDrawer.tsx'),
    part: 'templates',
    pages: { '/papers/tasks': 'templates' },
  },
  // How the decision queue («Нужно решить») titles this module's plans.
  decisionKinds: {
    'task.create': { titleKey: 'decision.create', icon: 'task' },
    'tasks.update': { titleKey: 'decision.update', icon: 'task' },
    'calendar.create_event': { titleKey: 'decision.calendarEvent', icon: 'calendar' },
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.tasks': 'Задачи' },
    en: { 'area.tasks': 'To-dos' },
  }),
})
