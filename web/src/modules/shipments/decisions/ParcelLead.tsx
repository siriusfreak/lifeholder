import { PlanLead, paramList, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { messages } from '../i18n.ts'

const OPS = ['received', 'returned', 'link'] as const

// shipments.change's lead: what is settled about each parcel — received on a day, sent back, or
// put with an order. The parcels themselves are the diff's records below it, labelled from the
// person's own records (the plan's params carry no tracking number); the order is the one the
// server resolved, named in the diff.
export function ParcelLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const items = paramList(d.params?.changes).map((c) => {
    const op = paramStr(c.op)
    if (!(OPS as readonly string[]).includes(op)) return op
    if (op === 'received') {
      const on = paramStr(c.on)
      return t('decision.lead.received', { date: on ? fmt.date(`${on}T12:00:00`) : '—' })
    }
    return t(`decision.lead.${op as 'returned' | 'link'}`)
  })
  return <PlanLead label={t('decision.lead.label')} items={items} testId="parcel-lead" />
}
