import { useQuery } from '@connectrpc/connect-query'
import { PlanLead, paramList, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { messages } from '../i18n.ts'
import { amt, BudgetService, useCategories } from '../queries.ts'

// budget.change's lead: each envelope with its category, its limit before and after, rollover
// switched on or off, and what the current period has spent against it, so a limit below the
// spending shows at once. The envelopes come from the page's own overview (one query, shared with
// «Бюджет»); one not loaded is named generically.
export function EnvelopeLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const cats = useCategories()
  const q = useQuery(BudgetService.method.getBudgetOverview, {})
  const envelopes = q.data?.envelopes ?? []
  const items = paramList(d.params?.changes).map((c) => {
    const env = envelopes.find((e) => e.id === paramStr(c.envelope_id))
    const name = env ? cats.name(env.categoryKey) : t('decision.lead.envelope')
    const parts: string[] = []
    const to = paramStr(c.amount)
    if (to) {
      parts.push(
        env
          ? t('decision.lead.limit', { from: fmt.money(amt(env.amount)), to: fmt.money(to) })
          : t('decision.lead.limitTo', { to: fmt.money(to) }),
      )
    }
    if (typeof c.rollover === 'boolean')
      parts.push(t(c.rollover ? 'decision.lead.rolloverOn' : 'decision.lead.rolloverOff'))
    if (env) parts.push(t('decision.lead.spent', { spent: fmt.money(amt(env.spent)) }))
    return `${name}: ${parts.join(' · ')}`
  })
  return <PlanLead label={t('decision.lead.label')} items={items} testId="envelope-lead" />
}
