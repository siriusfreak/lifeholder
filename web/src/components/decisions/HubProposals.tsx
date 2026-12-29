import { useQuery } from '@connectrpc/connect-query'
import { useT } from '../../i18n/I18nProvider.tsx'
import { ProposalsInbox } from '../../ui/kit/RecordTracker.tsx'
import { DecisionCard } from './DecisionCard.tsx'
import { decisionMessages } from './i18n.ts'
import { ActionsService, isBatchable, useDecisionActions } from './queries.ts'

// The agent's open plans for the records of one hub's page (PLAN §2.3 template 5, the tracker's
// «Предложения агента»): the same cards as Home's queue, the kinds the page's modules make, and
// one button for the plans a batch may take (C1 and C2 of the caller's own).
export function HubProposals({ kinds, testId }: { kinds: readonly string[]; testId?: string }) {
  const t = useT(decisionMessages)
  const acts = useDecisionActions()
  const q = useQuery(ActionsService.method.listDecisions, { kinds: [...kinds], pageSize: 50 })
  const plans = q.data?.items ?? []
  const ok = plans.filter(isBatchable).map((d) => d.id)
  const excluded = plans.length - ok.length
  return (
    <ProposalsInbox
      count={plans.length}
      hint={t('hub.hint')}
      {...(testId ? { testId } : {})}
      {...(ok.length > 0
        ? {
            batch: {
              label: `${t('hub.acceptAll', { n: ok.length })}${excluded > 0 ? ` · ${t('hub.excluded', { n: excluded })}` : ''}`,
              onPress: () => acts.batch.mutate({ ids: ok }),
              isDisabled: acts.batch.isPending,
            },
          }
        : {})}
    >
      {plans.map((d) => (
        <DecisionCard key={d.id} decision={d} />
      ))}
    </ProposalsInbox>
  )
}
