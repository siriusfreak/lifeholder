import { timestampDate } from '@bufbuild/protobuf/wkt'
import {
  type ComponentType,
  type LazyExoticComponent,
  lazy,
  type ReactNode,
  Suspense,
  useEffect,
  useId,
  useState,
} from 'react'
import { Link } from 'react-router'
import { useAssistant } from '../../app/assistant.tsx'
import type { DecisionKindDef } from '../../app/module.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ActorChip, Chip, RiskChip } from '../../ui/kit/Chip.tsx'
import { type DiffRecord, DiffView } from '../../ui/kit/DiffView.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import s from './DecisionCard.module.css'
import { EditDialog, ReasonDialog, type ReasonKind, RevertDialog } from './dialogs.tsx'
import { type DecisionKey, decisionMessages } from './i18n.ts'
import {
  approvalsChip,
  approvalsNote,
  decidedText,
  failedText,
  recordLabel,
  useDecisionLabels,
} from './labels.ts'
import {
  actorOf,
  type Decision,
  DecisionStatus,
  type DiffRow,
  daysLeft,
  isBatchable,
  isOpen,
  riskCode,
  useDecisionActions,
} from './queries.ts'

// How many records a card shows before «Показать все».
const RECORDS_SHOWN = 3

type Lead = LazyExoticComponent<ComponentType<{ decision: Decision }>>
// One lazy component per kind, made once: a new one per render would mount the lead anew.
const leads = new Map<string, Lead>()

function kindLead(kind: string, load: DecisionKindDef['lead']): Lead | undefined {
  if (!load) return undefined
  let c = leads.get(kind)
  if (!c) {
    c = lazy(load)
    leads.set(kind, c)
  }
  return c
}

const SOURCES = ['mail', 'scan', 'statement', 'web'] as const

// How a card shows the diff's fields, values and records (the kind's renderer, labels.ts).
export interface DiffText {
  field(field: string): string
  value(field: string, value: string): string | undefined
  record(row: DiffRow): string | undefined
  entity(entity: string): string
  amount?(row: DiffRow): ReactNode
}

const asSent: DiffText = {
  field: (f) => f,
  value: () => undefined,
  record: () => undefined,
  entity: () => '',
}

// The diff the server built, grouped by record (entity and id, or the label of a record known
// by it, e.g. a day), the dated records newest first; fields, values and records labelled by
// the kind's renderer.
export function diffRecords(
  rows: readonly DiffRow[],
  sharedLabel?: string,
  text: DiffText = asSent,
): DiffRecord[] {
  const byKey = new Map<string, { rows: DiffRow[]; at: number }>()
  rows.forEach((r, i) => {
    const key = `${r.entity}:${r.id || r.label}`
    const g = byKey.get(key) ?? { rows: [], at: i }
    g.rows.push(r)
    byKey.set(key, g)
  })
  const date = (g: { rows: DiffRow[] }) => g.rows[0]?.ref?.date ?? ''
  const groups = [...byKey.entries()].sort(([, a], [, b]) => {
    const x = date(a)
    const y = date(b)
    if (x && y && x !== y) return x < y ? 1 : -1
    return a.at - b.at
  })
  return groups.map(([key, g]) => {
    const first = g.rows[0]
    const label =
      (first && text.record(first)) ||
      first?.ref?.label ||
      first?.label ||
      (first && text.entity(first.entity)) ||
      key
    const title: ReactNode = (
      <span key={key} className={s.recordTitle}>
        {first?.ref?.url ? <Link to={first.ref.url}>{label}</Link> : label}
        {sharedLabel && g.rows.some((r) => r.shared) && (
          <Chip tone="private" icon={<Icon name="eye" size={12} />}>
            {sharedLabel}
          </Chip>
        )}
      </span>
    )
    const amount = first && text.amount?.(first)
    return {
      key,
      title,
      ...(amount ? { amount } : {}),
      rows: g.rows.map((r, i) => ({
        field: r.field ? text.field(r.field) : r.reason || `#${i + 1}`,
        before: r.before && !r.freeText ? (text.value(r.field, r.before) ?? r.before) : r.before,
        after: r.after && !r.freeText ? (text.value(r.field, r.after) ?? r.after) : r.after,
        ...(r.freeText ? { text: true } : {}),
      })),
    }
  })
}

export interface DecisionCardProps {
  decision: Decision
  // The card can join a batch approval: a checkbox when it may, a lock with why when not.
  selection?: { selected: boolean; onToggle: () => void }
  // The J/K cursor is on it.
  focused?: boolean
  // An agent changed it just now (the run-applied toast).
  highlighted?: boolean
  // Changes (a counter) open the edit dialog: the queue's E key.
  editSignal?: number
}

// The plan card (AGENT-FIRST §5а, shell/shell-home.html; one card on Home, in the assistant and
// in the journal): the server's diff first, the agent's explanation under it and signed as such,
// who made it and from what, the class the server computed, and what the caller may do. Nothing
// the agent wrote is a link.
export function DecisionCard({
  decision: d,
  selection,
  focused,
  highlighted,
  editSignal,
}: DecisionCardProps) {
  const t = useT(decisionMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const labels = useDecisionLabels()
  const assistant = useAssistant()
  const acts = useDecisionActions()
  const id = useId()
  const [expanded, setExpanded] = useState(false)
  const [dialog, setDialog] = useState<ReasonKind | 'revert' | 'edit' | null>(null)
  const editable = d.can?.edit === true && d.params !== undefined
  useEffect(() => {
    if (editSignal && editable) setDialog('edit')
  }, [editSignal, editable])
  const title = labels.title(d)
  const risk = riskCode(d.riskClass)
  const open = isOpen(d)
  const mine = d.author?.isMe ?? false
  const spouse = labels.spouse
  const useValue = labels.valueHook(d.kind)
  const valueFor = useValue()
  const KindLead = kindLead(d.kind, labels.lead(d.kind))
  const records = diffRecords(
    d.diff,
    spouse && mine ? t('visibleTo', { name: spouse }) : undefined,
    {
      field: (f) => labels.field(d.kind, f),
      value: valueFor,
      record: (r) => recordLabel(r.ref, fmt),
      entity: labels.entity,
      amount: (r) =>
        r.ref?.amount ? (
          <Amount value={r.ref.amount.amount} currency={r.ref.amount.currency} />
        ) : undefined,
    },
  )
  const shown = expanded ? records : records.slice(0, RECORDS_SHOWN)
  const hiddenRows = records.slice(shown.length).reduce((n, r) => n + r.rows.length, 0)
  const cut = Math.max(0, d.diffRecords - records.length)
  const days = open ? daysLeft(d) : undefined
  const reasons = new Set(d.riskReasons)
  const can = d.can
  const busy = acts.approve.isPending || acts.secondApprove.isPending || acts.reject.isPending
  const failure = acts.approve.error ?? acts.secondApprove.error
  const actor = actorOf(d)
  const chips: ReactNode[] = [
    <ActorChip
      key="author"
      kind={actor === 'human' ? 'human' : actor}
      name={labels.author(d)}
      {...(mine ? {} : { member: 'b' as const })}
    />,
  ]
  for (const src of SOURCES) {
    if (d.provenance?.sources.includes(src))
      chips.push(
        <Chip
          key={src}
          tone="warn"
          icon={<Icon name={src === 'mail' ? 'mail' : 'doc'} size={12} />}
        >
          {t(`source.${src}` as DecisionKey)}
        </Chip>,
      )
  }
  if (d.provenance?.privateSource)
    chips.push(
      <Chip key="private" tone="private" icon={<Icon name="lock" size={12} />}>
        {t('source.private')}
      </Chip>,
    )
  for (const c of d.cites)
    chips.push(
      <Chip key={c} tone="outline" icon={<Icon name="check" size={12} />}>
        {t('cites', { what: c })}
      </Chip>,
    )
  const approvals = approvalsChip(t, d, spouse, labels.others, mine)
  if (approvals)
    chips.push(
      <Chip
        key="approvals"
        tone={approvals.tone}
        icon={<Icon name={approvals.tone === 'ok' ? 'check' : 'users'} size={12} />}
      >
        {approvals.text}
      </Chip>,
    )
  const waitingNote = mine && open ? approvalsNote(t, d, spouse, labels.others) : undefined

  const ask = () =>
    assistant.ask({ chips: [{ id: `decision:${d.id}`, label: title, icon: 'spark' }] })

  return (
    <article
      className={s.card}
      aria-labelledby={`${id}-t`}
      // The queue's J/K cursor moves keyboard focus here (useQueueKeys), and says so.
      tabIndex={-1}
      data-queue-key={`d:${d.id}`}
      aria-current={focused ? 'true' : undefined}
      data-open={open ? '' : undefined}
      data-focused={focused ? '' : undefined}
      data-highlight={highlighted ? '' : undefined}
      data-decision={d.id}
    >
      <header className={s.head}>
        {selection &&
          open &&
          (isBatchable(d) ? (
            <Checkbox
              aria-label={t('act.select', { title })}
              isSelected={selection.selected}
              onChange={selection.onToggle}
            />
          ) : (
            <span
              className={s.lock}
              role="img"
              aria-label={t('act.locked', { why: blockText(t, d.batchBlock) })}
              title={t('act.locked', { why: blockText(t, d.batchBlock) })}
            >
              <Icon name="lock" size={14} />
            </span>
          ))}
        <h3 id={`${id}-t`} className={s.title}>
          {title}
        </h3>
        {risk && <RiskChip risk={risk} />}
      </header>
      <div className={s.chips}>
        {chips}
        {days !== undefined && (
          <span className={s.expiry}>
            <Icon name="clock" size={12} />
            {days === 0 ? t('expires.today') : t('expires.days', { n: days })}
          </span>
        )}
      </div>
      {KindLead && (
        <Suspense fallback={null}>
          <KindLead decision={d} />
        </Suspense>
      )}
      {records.length > 0 ? (
        <DiffView
          label={t('diff.label')}
          records={shown}
          {...(hiddenRows + cut > 0 || expanded
            ? {
                more: (
                  <span className={s.more}>
                    {hiddenRows + cut > 0 && t('diff.more', { n: hiddenRows + cut })}
                    {records.length > RECORDS_SHOWN && (
                      <Button variant="link" size="sm" onPress={() => setExpanded((x) => !x)}>
                        {expanded ? t('diff.showLess') : t('diff.showAll')}
                      </Button>
                    )}
                  </span>
                ),
              }
            : {})}
        />
      ) : (
        <p className={s.note}>{t('diff.nothing')}</p>
      )}
      {d.summary && (
        <section className={s.explain} aria-label={t('explanation')}>
          <span className={s.explainLabel}>
            <Icon name="spark" size={12} />
            {t('explanation')}
          </span>
          <p className={s.explainText}>{d.summary}</p>
        </section>
      )}
      {reasons.has('mail_taint_shared') && (
        <p className={s.note}>
          <Icon name="lock" size={14} />
          {t('note.mailShared')}
        </p>
      )}
      {reasons.has('visibility_unknown') && (
        <p className={s.note}>
          <Icon name="info" size={14} />
          {t('note.unverified')}
        </p>
      )}
      {reasons.has('free_text_untrusted') && (
        <p className={s.note}>
          <Icon name="info" size={14} />
          {t('note.freeText')}
        </p>
      )}
      {waitingNote && (
        <p className={s.note}>
          <Icon name="users" size={14} />
          {waitingNote}
        </p>
      )}
      {d.provenance?.privateSource && (
        <p className={s.note}>
          <Icon name="lock" size={14} />
          {t('note.privateSource')}
        </p>
      )}
      {!open && <StatusLine d={d} spouse={spouse} consent={labels.consent(d.consent)} fmt={fmt} />}
      {failure && (
        <p className={s.error} role="alert">
          {errorText(failure)}
        </p>
      )}
      <footer className={s.actions}>
        {/* isPending, not isDisabled, on approve: a disabled button drops the focus to <body>. */}
        {can?.approve && (
          <Button variant="pri" isPending={busy} onPress={() => acts.approve.mutate({ id: d.id })}>
            {t('act.approve')}
          </Button>
        )}
        {can?.secondApprove && (
          <Button
            variant="pri"
            isDisabled={busy}
            onPress={() => acts.secondApprove.mutate({ id: d.id })}
          >
            {t('act.secondApprove')}
          </Button>
        )}
        {editable && <Button onPress={() => setDialog('edit')}>{t('act.edit')}</Button>}
        {can?.reject && (
          <Button variant="ghost" onPress={() => setDialog('reject')}>
            {t('act.reject')}
          </Button>
        )}
        {can?.object && (
          <Button variant="ghost" onPress={() => setDialog('object')}>
            {t('act.object')}
          </Button>
        )}
        {can?.veto && (
          <Button variant="danger-soft" onPress={() => setDialog('veto')}>
            {t('act.veto')}
          </Button>
        )}
        {can?.revert && (
          <Button icon={<Icon name="undo" size={14} />} onPress={() => setDialog('revert')}>
            {t('act.revert')}
          </Button>
        )}
        {mine && (
          <span className={s.end}>
            <Button variant="ghost" icon={<Icon name="spark" size={14} />} onPress={ask}>
              {t('act.ask')}
            </Button>
          </span>
        )}
      </footer>
      {(dialog === 'reject' || dialog === 'object' || dialog === 'veto') && (
        <ReasonDialog
          kind={dialog}
          planTitle={title}
          onClose={() => setDialog(null)}
          onSubmit={(note) => {
            const req = { id: d.id, note }
            return dialog === 'reject'
              ? acts.reject.mutateAsync(req)
              : dialog === 'object'
                ? acts.object.mutateAsync(req)
                : acts.veto.mutateAsync(req)
          }}
        />
      )}
      {dialog === 'revert' && (
        <RevertDialog
          title={t('revert.title')}
          message={t('revert.message')}
          confirmLabel={t('revert.confirm')}
          decision={d}
          onClose={() => setDialog(null)}
          onRevert={async () => (await acts.revert.mutateAsync({ id: d.id })).report}
        />
      )}
      {dialog === 'edit' && d.params && (
        <EditDialog
          planTitle={title}
          params={d.params}
          schema={d.paramsSchema}
          fieldLabel={(k) => labels.field(d.kind, k)}
          valueLabel={valueFor}
          onClose={() => setDialog(null)}
          onSave={(params) => acts.edit.mutateAsync({ id: d.id, params })}
        />
      )}
    </article>
  )
}

export function blockText(t: ReturnType<typeof useT<DecisionKey>>, block: string): string {
  const key = `block.${block}` as DecisionKey
  return block && key in decisionMessages.ru ? t(key) : block
}

const STATUS_KEY: Partial<Record<DecisionStatus, DecisionKey>> = {
  [DecisionStatus.APPROVED]: 'status.approved',
  [DecisionStatus.REJECTED]: 'status.rejected',
  [DecisionStatus.EXECUTED]: 'status.executed',
  [DecisionStatus.REVERTED]: 'status.reverted',
  [DecisionStatus.FAILED]: 'status.failed',
  [DecisionStatus.SUPERSEDED]: 'status.superseded',
}

// A decided plan's line: its state, who decided and how («утверждено вами · в разговоре»), and
// when.
function StatusLine({
  d,
  spouse,
  consent,
  fmt,
}: {
  d: Decision
  spouse: string
  consent: string
  fmt: ReturnType<typeof useLocale>['fmt']
}) {
  const t = useT(decisionMessages)
  const key = STATUS_KEY[d.status]
  const parts: string[] = []
  if (key) parts.push(t(key))
  const who = decidedText(t, d, spouse, consent)
  if (who) parts.push(who)
  if (d.status === DecisionStatus.FAILED && d.error) parts.push(failedText(t, d.error))
  if (d.status === DecisionStatus.REVERTED)
    parts.push(d.revertedByMe ? t('reverted.byMe') : t('reverted.byOther', { name: spouse }))
  const at = d.revertedAt ?? d.executedAt ?? d.decidedAt
  if (at) parts.push(fmt.dateTime(timestampDate(at).toISOString()))
  return <p className={s.status}>{parts.join(' · ')}</p>
}
