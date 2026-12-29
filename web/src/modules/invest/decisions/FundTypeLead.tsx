import { PlanLead, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { isFundCategory, TEILFREISTELLUNG } from '../kinds.ts'
import { navMessages } from '../navI18n.ts'

// invest.fund_type_set's lead: what the new fund type means for the tax — the share of
// distributions, gains and the Vorabpauschale the Teilfreistellung leaves untaxed, and that the
// person confirms the type (it then no longer counts as an unclassified fund). The security itself
// is the diff's record below it, named by the server.
export function FundTypeLead({ decision: d }: { decision: Decision }) {
  const t = useT(navMessages)
  const cat = paramStr(d.params?.fund_category)
  if (!isFundCategory(cat)) return null
  return (
    <PlanLead
      label={t('decision.lead.label')}
      items={[
        t('decision.lead.fundType', {
          name: t(`decision.category.${cat}`),
          pct: TEILFREISTELLUNG[cat],
        }),
      ]}
      note={t('decision.lead.confirmed')}
      testId="fund-type-lead"
    />
  )
}
