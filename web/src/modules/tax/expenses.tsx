import type { DescMessage, DescMethodUnary } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import type { ReactNode } from 'react'
import { WorkClaimStatus } from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { localizeDecimal } from '../../i18n/format.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import css from './expenses.module.css'
import { messages } from './i18n.ts'
import { useInvalidateTax } from './rpc.ts'

// Pieces the sections of «Налоги → Расходы» share (T7.4): the section's head, the privacy note,
// a work claim's decision, a calculation's figures, and the mutation that refreshes every tax
// view once the server answered.

export function SectionHead({
  title,
  lead,
  actions,
}: {
  title: ReactNode
  lead?: ReactNode
  actions?: ReactNode
}) {
  return (
    <div className={css.head}>
      <div className={css.headText}>
        <h2 className={css.title}>{title}</h2>
        {lead && <p className={css.lead}>{lead}</p>}
      </div>
      {actions && <div className={css.actions}>{actions}</div>}
    </div>
  )
}

// What the spouse does not see here (trips, medicine, Unterhalt are the caller's own).
export function PrivateNote({ children, testId }: { children: ReactNode; testId?: string }) {
  return (
    <p className={css.private} data-testid={testId}>
      <span className={css.privateIcon} aria-hidden="true">
        <Icon name="lock" size={14} />
      </span>
      <span>{children}</span>
    </p>
  )
}

// A mutation of a tax module that refreshes every tax query when it settles: its isPending lasts
// until the views have the server's new figures, so a second decision never acts on stale ones.
export function useTaxMutation<I extends DescMessage, O extends DescMessage>(
  method: DescMethodUnary<I, O>,
) {
  const invalidate = useInvalidateTax()
  return useMutation(method, { onSettled: () => invalidate() })
}

// The first failure of a few mutations as one line under the section's head.
export function MutationError({
  errors,
  text,
  testId,
}: {
  errors: readonly unknown[]
  text: (reason: string) => string
  testId?: string
}) {
  const errorText = useDescribeError(messages)
  const err = errors.find((e) => e)
  if (!err) return null
  return (
    <p className={css.error} role="alert" data-testid={testId}>
      {text(errorText(err))}
    </p>
  )
}

export interface ClaimLabels {
  status: (s: 'suggested' | 'accepted' | 'dismissed') => string
  accept: string
  dismiss: string
  share: string
  shareHint: string
}

const CLAIM_STATUS: Record<number, 'suggested' | 'accepted' | 'dismissed'> = {
  [WorkClaimStatus.SUGGESTED]: 'suggested',
  [WorkClaimStatus.ACCEPTED]: 'accepted',
  [WorkClaimStatus.DISMISSED]: 'dismissed',
}

// The owner's decision on a work claim (the year's trips, Bewerbungskosten, a move): its state,
// accept or not, and — once accepted — whether the amount goes into the joint return.
export function ClaimBar({
  labels,
  status,
  share,
  amount,
  busy,
  onStatus,
  onShare,
  testId,
}: {
  labels: ClaimLabels
  status: WorkClaimStatus
  share: boolean
  amount?: ReactNode
  busy: boolean
  onStatus: (s: WorkClaimStatus) => void
  onShare: (v: boolean) => void
  testId: string
}) {
  const name = CLAIM_STATUS[status] ?? 'suggested'
  return (
    <div className={css.claim} data-testid={testId} data-status={name}>
      <Chip tone={name === 'accepted' ? 'ok' : name === 'dismissed' ? 'neutral' : 'agent'}>
        {labels.status(name)}
      </Chip>
      {amount}
      <span className={css.grow} />
      {name !== 'accepted' && (
        <Button
          variant="pri"
          size="sm"
          isDisabled={busy}
          data-testid={`${testId}-accept`}
          onPress={() => onStatus(WorkClaimStatus.ACCEPTED)}
        >
          {labels.accept}
        </Button>
      )}
      {name !== 'dismissed' && (
        <Button
          size="sm"
          isDisabled={busy}
          data-testid={`${testId}-dismiss`}
          onPress={() => onStatus(WorkClaimStatus.DISMISSED)}
        >
          {labels.dismiss}
        </Button>
      )}
      {name === 'accepted' && (
        <Switch
          isSelected={share}
          isDisabled={busy}
          onChange={onShare}
          description={labels.shareHint}
          data-testid={`${testId}-share`}
        >
          {labels.share}
        </Switch>
      )}
    </div>
  )
}

export interface CalcRow {
  label: ReactNode
  value: string | ReactNode
  total?: boolean
  testId?: string
}

// The figures of a calculation: label at the left, the amount (a decimal string) at the right.
export function Calc({ rows, testId }: { rows: readonly CalcRow[]; testId?: string }) {
  return (
    <dl className={css.calc} data-testid={testId}>
      {rows.map((r, i) => (
        <div
          // biome-ignore lint/suspicious/noArrayIndexKey: a fixed list of figures
          key={i}
          className={r.total ? css.calcTotal : undefined}
          data-testid={r.testId}
        >
          <dt>{r.label}</dt>
          <dd>{typeof r.value === 'string' ? <Amount value={r.value} /> : r.value}</dd>
        </div>
      ))}
    </dl>
  )
}

// A decimal the person types («12,5», «1.234,50») as the request's decimal string: undefined
// when empty, what cannot be read as typed (the request's pattern names it).
export function decimalOf(text: string): string | undefined {
  const v = text.trim().replace(/\s/g, '')
  if (v === '') return undefined
  const lastComma = v.lastIndexOf(',')
  const lastDot = v.lastIndexOf('.')
  const out = lastComma > lastDot ? v.replace(/\./g, '').replace(',', '.') : v.replace(/,/g, '')
  return /^-?\d+(\.\d+)?$/.test(out) ? out : v
}

// shareProblem is words when a share in percent is typed outside 0–100 or not as a number (the
// requests take the fraction as a free decimal: 150 would be clamped to 100 % silently and «abc»
// refused with a bare 400); undefined when it is fine or empty.
export function shareProblem(text: string, words: string): string | undefined {
  const v = decimalOf(text)
  if (v === undefined) return undefined
  const n = Number(v)
  return Number.isFinite(n) && n >= 0 && n <= 100 ? undefined : words
}

// A whole number the person types; NaN when it is none (the request's range names it).
export function intOf(text: string): number {
  const v = text.trim()
  return /^-?\d+$/.test(v) ? Number(v) : Number.NaN
}

// A decimal the server sent as the person edits it: «13,5» in ru, «13.5» in en; '' for zero
// when blank says the same.
export function editText(v: string | undefined, locale: string, zeroBlank = false): string {
  if (!v) return ''
  if (zeroBlank && Number(v) === 0) return ''
  return localizeDecimal(v, locale)
}

// A bar towards a threshold: what counts (fill), what may still count (ghost) and the threshold
// (the marker), scaled so the marker sits inside. Decorative: the figures are written beside it.
export function ThresholdBar({
  fill,
  ghost = 0,
  marker,
  label,
}: {
  fill: number
  ghost?: number
  marker: number
  label: string
}) {
  const scale = Math.max(marker * 1.15, fill + ghost, 1)
  const pct = (x: number) => `${Math.max(0, Math.min(100, (x / scale) * 100))}%`
  return (
    <div className={css.bar} role="img" aria-label={label}>
      <div className={css.barFill} style={{ width: pct(fill) }} />
      <div className={css.barGhost} style={{ width: pct(ghost) }} />
      <div className={css.barMarker} style={{ left: pct(marker) }} />
    </div>
  )
}
