import { type ReactNode, useState } from 'react'
import { links } from '../../../app/links.ts'
import { blockText } from '../../../components/decisions/DecisionCard.tsx'
import { decisionMessages } from '../../../components/decisions/i18n.ts'
import { records, useDecisionLabels } from '../../../components/decisions/labels.ts'
import {
  type Decision,
  daysLeft,
  isBatchable,
  riskCode,
  useDecisionActions,
} from '../../../components/decisions/queries.ts'
import { type TFunction, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon } from '../../../ui/icons.tsx'
import { Button, ButtonLink } from '../../../ui/kit/Button.tsx'
import { Chip, RiskChip } from '../../../ui/kit/Chip.tsx'
import { Popover, PopoverTrigger } from '../../../ui/kit/Popover.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { batchable, type Item, openDecisions } from '../queries.ts'
import s from './DenseQueue.module.css'

type T = TFunction<MessageKey<typeof messages>>

// Rows a group shows before «Показать ещё».
const GROUP_ROWS = 8
const SOURCES = ['mail', 'scan', 'statement', 'web'] as const

export interface DenseQueueProps {
  items: readonly Item[]
  selected: ReadonlySet<string>
  onToggle: (id: string) => void
  onSelectMany: (ids: readonly string[], on: boolean) => void
  focusedKey: string | null
  highlighted: ReadonlySet<string>
}

interface SessionGroup {
  key: string
  decisions: Decision[]
}

// The plans by task (agent session): the spouse's plans form one group, plans without a session
// another.
export function bySession(decisions: readonly Decision[]): SessionGroup[] {
  const out = new Map<string, Decision[]>()
  for (const d of decisions) {
    const key = !d.author?.isMe ? 'spouse' : d.sessionId
    out.set(key, [...(out.get(key) ?? []), d])
  }
  return [...out.entries()].map(([key, decisions]) => ({ key, decisions }))
}

// The dense queue (shell/queue-dense.html): a table of plans by task, groups that fold, only C1
// and C2 selectable (the others show a lock and why), and the excluded count with its reasons.
export function DenseQueue(props: DenseQueueProps) {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const open = openDecisions(props.items)
  const ok = batchable(props.items).map((d) => d.id)
  const excluded = open.filter((d) => !isBatchable(d))
  const all = ok.length > 0 && ok.every((x) => props.selected.has(x))
  const reasons = new Map<string, number>()
  for (const d of excluded) reasons.set(d.batchBlock, (reasons.get(d.batchBlock) ?? 0) + 1)
  return (
    <section className={s.table} aria-label={t('page.title')}>
      <div className={s.top}>
        {ok.length > 0 && (
          <Checkbox
            isSelected={all}
            isIndeterminate={!all && ok.some((x) => props.selected.has(x))}
            onChange={(on) => props.onSelectMany(ok, on)}
          >
            {t('dense.selectAll', { n: ok.length })}
          </Checkbox>
        )}
        {excluded.length > 0 && (
          <PopoverTrigger>
            <Button variant="ghost" size="sm" icon={<Icon name="info" size={14} />}>
              {t('dense.excluded', { n: excluded.length })}
            </Button>
            <Popover label={t('dense.excludedTitle', { n: excluded.length })}>
              <b>{t('dense.excludedTitle', { n: excluded.length })}</b>
              <ul className={s.reasons}>
                {[...reasons.entries()].map(([why, n]) => (
                  <li key={why}>
                    {n} — {blockText(td, why)}
                  </li>
                ))}
              </ul>
              <p className={s.note}>{t('dense.excludedNote')}</p>
            </Popover>
          </PopoverTrigger>
        )}
      </div>
      <table className={s.grid}>
        <thead>
          <tr>
            <th scope="col" className={s.check}>
              <span className={s.sr}>{t('keys.select')}</span>
            </th>
            <th scope="col">{t('dense.class')}</th>
            <th scope="col">{t('dense.plan')}</th>
            <th scope="col">{t('dense.author')}</th>
            <th scope="col">{t('dense.source')}</th>
            <th scope="col" className={s.num}>
              {t('dense.changes')}
            </th>
            <th scope="col" className={s.num}>
              {t('dense.expires')}
            </th>
            <th scope="col">
              <span className={s.sr}>{t('dense.action')}</span>
            </th>
          </tr>
        </thead>
        {bySession(open).map((g) => (
          <Group key={g.key} t={t} group={g} {...props} />
        ))}
      </table>
    </section>
  )
}

function Group({
  t,
  group,
  selected,
  onToggle,
  focusedKey,
  highlighted,
}: DenseQueueProps & { t: T; group: SessionGroup }) {
  const labels = useDecisionLabels()
  const [folded, setFolded] = useState(false)
  const [all, setAll] = useState(false)
  const first = group.decisions[0]
  const title =
    group.key === 'spouse'
      ? t('dense.spouse', { name: labels.spouse })
      : group.key === ''
        ? t('dense.noSession')
        : first
          ? labels.author(first)
          : ''
  const counts = new Map<string, number>()
  for (const d of group.decisions) {
    const r = riskCode(d.riskClass) ?? '?'
    counts.set(r, (counts.get(r) ?? 0) + 1)
  }
  const rows = all ? group.decisions : group.decisions.slice(0, GROUP_ROWS)
  return (
    <tbody>
      <tr className={s.groupRow}>
        <th scope="rowgroup" colSpan={8}>
          <span className={s.groupHead}>
            <b>{title}</b>
            <span className={s.muted}>{t('dense.plans', { n: group.decisions.length })}</span>
            {[...counts.entries()].map(([r, n]) => (
              <span key={r} className={s.muted}>
                {r} {n}
              </span>
            ))}
            <Button
              variant="link"
              size="sm"
              icon={<Icon name={folded ? 'chevronDown' : 'chevron'} size={14} />}
              onPress={() => setFolded((x) => !x)}
            >
              {folded ? t('group.expand') : t('group.collapse')}
            </Button>
          </span>
        </th>
      </tr>
      {!folded &&
        rows.map((d) => (
          <Row
            key={d.id}
            d={d}
            selected={selected.has(d.id)}
            onToggle={() => onToggle(d.id)}
            focused={focusedKey === `d:${d.id}`}
            highlighted={highlighted.has(d.id)}
          />
        ))}
      {!folded && group.decisions.length > rows.length && (
        <tr>
          <td colSpan={8} className={s.more}>
            <Button size="sm" onPress={() => setAll(true)}>
              {t('dense.plans', { n: group.decisions.length - rows.length })}
            </Button>
          </td>
        </tr>
      )}
    </tbody>
  )
}

function Row({
  d,
  selected,
  onToggle,
  focused,
  highlighted,
}: {
  d: Decision
  selected: boolean
  onToggle: () => void
  focused: boolean
  highlighted: boolean
}) {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const labels = useDecisionLabels()
  const acts = useDecisionActions()
  const risk = riskCode(d.riskClass)
  const title = labels.title(d)
  const days = daysLeft(d)
  const src: ReactNode[] = SOURCES.filter((x) => d.provenance?.sources.includes(x)).map((x) => (
    <Chip key={x} tone="warn">
      {t(`dense.source.${x}`)}
    </Chip>
  ))
  if (d.provenance?.privateSource)
    src.push(
      <Chip key="private" tone="private">
        {t('dense.source.private')}
      </Chip>,
    )
  return (
    <tr
      className={s.row}
      tabIndex={-1}
      data-decision={d.id}
      data-queue-key={`d:${d.id}`}
      aria-current={focused ? 'true' : undefined}
      data-focused={focused ? '' : undefined}
      data-highlight={highlighted ? '' : undefined}
      aria-selected={selected}
    >
      <td className={s.check}>
        {isBatchable(d) ? (
          <Checkbox
            aria-label={td('act.select', { title })}
            isSelected={selected}
            onChange={onToggle}
          />
        ) : (
          <span
            className={s.lock}
            role="img"
            aria-label={td('act.locked', { why: blockText(td, d.batchBlock) })}
            title={td('act.locked', { why: blockText(td, d.batchBlock) })}
          >
            <Icon name="lock" size={12} />
          </span>
        )}
      </td>
      <td>{risk && <RiskChip risk={risk} compact />}</td>
      <td className={s.plan}>{title}</td>
      <td className={s.muted}>{labels.author(d)}</td>
      <td>{src}</td>
      <td className={s.num}>{records(d)}</td>
      <td className={s.num}>
        {days === undefined
          ? '—'
          : days === 0
            ? td('expires.today')
            : td('expires.days', { n: days })}
      </td>
      <td className={s.action}>
        {isBatchable(d) ? (
          <Button size="sm" variant="ghost" onPress={() => acts.approve.mutate({ id: d.id })}>
            {td('act.approve')}
          </Button>
        ) : (
          <ButtonLink size="sm" variant="ghost" href={links.decision(d.id)}>
            {t('row.open')}
          </ButtonLink>
        )}
      </td>
    </tr>
  )
}
