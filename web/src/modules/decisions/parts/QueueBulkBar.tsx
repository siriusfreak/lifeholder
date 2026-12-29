import { useEffect, useRef, useState } from 'react'
import { blockText } from '../../../components/decisions/DecisionCard.tsx'
import { ReasonDialog } from '../../../components/decisions/dialogs.tsx'
import { decisionMessages } from '../../../components/decisions/i18n.ts'
import { records } from '../../../components/decisions/labels.ts'
import {
  type Decision,
  riskCode,
  useDecisionActions,
} from '../../../components/decisions/queries.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { BulkBar } from '../../../ui/kit/BulkBar.tsx'
import { toast } from '../../../ui/kit/Toast.tsx'
import { messages } from '../i18n.ts'

// The batch approval of the queue (AGENT-FIRST §5а): only C1 and C2 of the caller's own, never
// what the server leaves out; it says what the selection holds and how many of its plans touch
// shared records. «Принять все C1 и C2» of a group and ⌘↵ come in through accept.
export function QueueBulkBar({
  decisions,
  accept,
  onAccept,
  onAccepted,
  onClear,
}: {
  decisions: readonly Decision[]
  accept: readonly string[] | null
  onAccept: () => void
  onAccepted: () => void
  onClear: () => void
}) {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const errorText = useDescribeError()
  const acts = useDecisionActions()
  const [rejecting, setRejecting] = useState(false)
  const running = useRef(false)

  useEffect(() => {
    if (!accept || accept.length === 0 || running.current) return
    running.current = true
    acts.batch
      .mutateAsync({ ids: [...accept] })
      .then((res) => {
        const failed = res.results.filter((r) => r.error !== '')
        toast({
          message: t('bulk.done', {
            ok: res.results.length - failed.length,
            n: res.results.length,
          }),
          tone: failed.length > 0 ? 'info' : 'ok',
          ...(failed.length > 0
            ? {
                detail: t('bulk.failed', {
                  n: failed.length,
                  why: [...new Set(failed.map((f) => blockText(td, f.error)))].join(', '),
                }),
              }
            : {}),
        })
        onClear()
      })
      .catch((err: unknown) => toast({ message: errorText(err), tone: 'danger' }))
      .finally(() => {
        running.current = false
        onAccepted()
      })
  }, [accept, acts.batch, onAccepted, onClear, t, td, errorText])

  if (decisions.length === 0) return null
  const classes = [...new Set(decisions.map((d) => riskCode(d.riskClass) ?? '?'))]
    .sort()
    .join(' · ')
  const changes = decisions.reduce((n, d) => n + Math.max(records(d), d.diff.length), 0)
  const shared = decisions.filter((d) => d.shared).length
  return (
    <>
      <BulkBar
        count={decisions.length}
        meta={
          <>
            <span>{t('bulk.changes', { classes, n: changes })}</span>
            {shared > 0 && <span>{t('bulk.shared', { n: shared })}</span>}
          </>
        }
        actions={[
          {
            label: t('bulk.accept', { n: decisions.length }),
            primary: true,
            shortcut: '⌘↵',
            onPress: onAccept,
            isDisabled: acts.batch.isPending,
          },
          { label: t('bulk.reject'), onPress: () => setRejecting(true) },
        ]}
        onClear={onClear}
      />
      {rejecting && (
        <ReasonDialog
          kind="reject"
          planTitle={t('bulk.rejectTitle', { n: decisions.length })}
          onClose={() => setRejecting(false)}
          onSubmit={async (note) => {
            for (const d of decisions) await acts.reject.mutateAsync({ id: d.id, note })
            onClear()
          }}
        />
      )}
    </>
  )
}
