import { createQueryOptions, useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { subscribeNotices } from '../api/events.ts'
import { decisionMessages } from '../components/decisions/i18n.ts'
import { records, useDecisionLabels } from '../components/decisions/labels.ts'
import {
  ActionsService,
  Consent,
  type Decision,
  DecisionStatus,
  Origin,
  useDecisionActions,
} from '../components/decisions/queries.ts'
import { useT } from '../i18n/I18nProvider.tsx'
import { toast } from '../ui/kit/Toast.tsx'
import type { Mark } from './agentRuns.tsx'
import { links } from './links.ts'

// The heavy half of AgentRunsProvider, in its own chunk: it reads the plan an actions.executed
// notice names, says «Агент изменил N записей · Посмотреть · Отменить» and hands the provider
// the records to mark. Not for what the person approved in this app themselves: they know.

// An agent applied it without the person pressing a button here: an MCP client after a «yes» in
// its conversation, a policy, or the spouse's approval of their agent's plan. Not a rule that
// applied itself (a bank import runs dozens; they have no consent and usually no diff), and not a
// plan with no records to show.
export function agentApplied(d: Decision): boolean {
  if (d.status !== DecisionStatus.EXECUTED) return false
  if (d.origin === Origin.USER || d.origin === Origin.RULE) return false
  if (d.consent === Consent.UNSPECIFIED || d.diff.length === 0) return false
  return d.consent !== Consent.APP || !d.decidedByMe
}

const RevertDialog = lazy(() =>
  import('../components/decisions/dialogs.tsx').then((m) => ({ default: m.RevertDialog })),
)

export default function AgentRunsListener({ onMark }: { onMark: (m: Mark) => void }) {
  const t = useT(decisionMessages)
  const transport = useTransport()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const labels = useDecisionLabels()
  const acts = useDecisionActions()
  const [reverting, setReverting] = useState<Decision | null>(null)
  const latest = useRef({ t, labels, navigate, onMark })
  latest.current = { t, labels, navigate, onMark }

  useEffect(
    () =>
      subscribeNotices((n) => {
        if (n.kind !== 'actions.executed' || !n.subject_id) return
        const id = n.subject_id
        void queryClient
          .fetchQuery(createQueryOptions(ActionsService.method.getDecision, { id }, { transport }))
          .then((res) => {
            const d = res.decision
            if (!d || !agentApplied(d)) return
            const { t, labels, navigate, onMark } = latest.current
            onMark({ decision: d.id, records: d.diff.map((r) => `${r.entity}:${r.id}`) })
            toast({
              message: t('toast.applied', { n: records(d) }),
              detail: `${labels.title(d)} · ${labels.author(d)}`,
              tone: 'agent',
              actions: [
                { label: t('toast.view'), onAction: () => navigate(links.decision(d.id)) },
                ...(d.can?.revert
                  ? [{ label: t('toast.undo'), onAction: () => setReverting(d) }]
                  : []),
              ],
            })
          })
          .catch(() => undefined)
      }),
    [queryClient, transport],
  )

  if (!reverting) return null
  return (
    <Suspense fallback={null}>
      <RevertDialog
        title={t('revert.title')}
        message={t('revert.message')}
        confirmLabel={t('revert.confirm')}
        decision={reverting}
        onClose={() => setReverting(null)}
        onRevert={async () => (await acts.revert.mutateAsync({ id: reverting.id })).report}
      />
    </Suspense>
  )
}
