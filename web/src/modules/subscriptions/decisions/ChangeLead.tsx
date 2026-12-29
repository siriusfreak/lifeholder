import { PlanLead, paramList, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { messages } from '../i18n.ts'

const OPS = ['confirm', 'ignore', 'rename'] as const
type Op = (typeof OPS)[number]

// subscriptions.change's lead: how many subscriptions each operation takes («Подтвердить · 2»), and
// each new name as the agent wrote it, in full and as plain text. The subscriptions themselves are
// the diff's records below it.
export function ChangeLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const counts = new Map<Op, number>()
  const names: string[] = []
  for (const it of paramList(d.params?.items)) {
    const op = paramStr(it.op)
    if (!(OPS as readonly string[]).includes(op)) continue
    if (op === 'rename') names.push(paramStr(it.name))
    else counts.set(op as Op, (counts.get(op as Op) ?? 0) + 1)
  }
  const items = [
    ...[...counts].map(([op, n]) =>
      t('decision.lead.count', { what: t(`decision.lead.${op}`), n }),
    ),
    ...names.map((name) => t('decision.lead.rename', { name })),
  ]
  return <PlanLead label={t('decision.lead.label')} items={items} testId="subs-change-lead" />
}
