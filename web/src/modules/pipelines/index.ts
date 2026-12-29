import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { pipelinesKeys } from './keys.ts'

const page = (tab: 'rules' | 'proposals' | 'runs') => async () => {
  const m = await import('./PipelinesPage.tsx')
  return { Component: { rules: m.RulesTab, proposals: m.ProposalsTab, runs: m.RunsTab }[tab] }
}

export default defineModule({
  id: 'pipelines',
  requires: ['pipelines'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'pipeline',
  hub: 'system',
  order: 30,
  path: '/system/automation',
  scope: 'household',
  tabs: [{ id: 'automation', labelKey: 'hub.tab', path: '/system/automation', count: true }],
  routes: [
    {
      path: 'system/automation',
      lazy: async () => ({ Component: (await import('./PipelinesPage.tsx')).PipelinesLayout }),
      children: [
        { index: true, lazy: page('rules') },
        { path: 'proposals', lazy: page('proposals') },
        { path: 'runs', lazy: page('runs') },
      ],
    },
  ],
  // Rule changes and runs arrive as pipeline.*; the proposals they make are decisions, refreshed
  // by the actions.* events (the decisions manifest). An executed task.create changes nothing here.
  eventKinds: {
    'pipeline.*': [pipelinesKeys.all],
  },
  // How the decision queue («Нужно решить») titles this module's plans.
  decisionKinds: {
    // The server lists a proposed rule as rows: its name, trigger, condition and steps.
    'pipeline.create_rule': {
      titleKey: 'decision.createRule',
      icon: 'rule',
      fields: {
        name: 'decision.field.name',
        trigger: 'decision.field.trigger',
        condition: 'decision.field.condition',
        step_1: 'decision.field.step1',
        step_2: 'decision.field.step2',
        step_3: 'decision.field.step3',
        step_4: 'decision.field.step4',
        step_5: 'decision.field.step5',
      },
    },
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.pipelines': 'Пайплайны' },
    en: { 'area.pipelines': 'Pipelines' },
  }),
})
