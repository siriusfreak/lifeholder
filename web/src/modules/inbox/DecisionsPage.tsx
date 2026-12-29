import { useQuery } from '@connectrpc/connect-query'
import { links } from '../../app/links.ts'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { ActionsService } from '../../components/decisions/queries.ts'
import { InboxHeader } from '../../components/inbox/InboxHeader.tsx'
import { useT } from '../../i18n/I18nProvider.tsx'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { messages } from './i18n.ts'
import { INBOX_PLAN_KINDS } from './kinds.ts'
import s from './mail.module.css'

// «Входящие → Решения» (papers/inbox-decisions.html): the agent's open plans for what came in —
// Gmail labels and archive, scans to merge — as the same cards as Home's queue, with one button
// for those a batch may take. Everything decided is on Home («Решения», ?decision=).
export function DecisionsPage() {
  const t = useT(messages)
  const q = useQuery(ActionsService.method.listDecisions, {
    kinds: [...INBOX_PLAN_KINDS],
    pageSize: 50,
  })
  return (
    <div className={s.page}>
      <InboxHeader>
        <ButtonLink size="sm" variant="ghost" href={links.hub('home')}>
          {t('decisions.all')}
        </ButtonLink>
      </InboxHeader>
      <p className={s.stamp}>{t('decisions.lead')}</p>
      {q.isPending ? (
        <Skeleton rows={3} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <EmptyState tone="ok" title={t('decisions.none')} />
      ) : (
        <HubProposals kinds={INBOX_PLAN_KINDS} testId="inbox-proposals" />
      )}
    </div>
  )
}
