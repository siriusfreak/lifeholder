import type { ReactNode } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import './Chip.css'
import { kitMessages } from './messages.ts'

export type ChipTone =
  | 'neutral'
  | 'ok'
  | 'warn'
  | 'danger'
  | 'info'
  | 'private'
  | 'agent'
  | 'accent'
  | 'date'
  | 'outline'
  | 'reverted'
  | 'plain'

// A small label (ds.css .chip). Not interactive: a filter that can be removed is a FilterChip.
export function Chip({
  tone = 'neutral',
  icon,
  title,
  children,
}: {
  tone?: ChipTone
  icon?: ReactNode
  title?: string
  children: ReactNode
}) {
  return (
    // A cut text still says what it is: the whole text is its title. The text has a box of its
    // own, so the ellipsis shows (a flex container's bare text is cut without one).
    <span
      className="kit-chip"
      data-tone={tone}
      title={title ?? (typeof children === 'string' ? children : undefined)}
    >
      {icon && (
        <span className="kit-chip-icon" aria-hidden="true">
          {icon}
        </span>
      )}
      <span className="kit-chip-text">{children}</span>
    </span>
  )
}

export type StatusTone =
  | 'neutral'
  | 'ok'
  | 'warn'
  | 'danger'
  | 'info'
  | 'private'
  | 'agent'
  | 'accent'

// A record's state with a coloured dot («Оплачено», «Просрочено»): the word carries the meaning,
// the colour only repeats it.
export function StatusChip({ tone, children }: { tone: StatusTone; children: ReactNode }) {
  return (
    <span className="kit-chip" data-tone={tone}>
      <span className="kit-chip-dot" aria-hidden="true" />
      {children}
    </span>
  )
}

export type RiskClass = 'R' | 'P' | 'C1' | 'C2' | 'C3' | 'X'

const RISK_KEY = {
  R: 'kit.risk.r',
  P: 'kit.risk.p',
  C1: 'kit.risk.c1',
  C2: 'kit.risk.c2',
  C3: 'kit.risk.c3',
  X: 'kit.risk.x',
} as const

// The risk class of an agent action, as the server computed it (fixed vocabulary: C1 «своя
// запись» · C2 «общее или массово» · C3 «структурное» · X «внешнее, необратимо»). Compact shows
// only the code and keeps the words as its name.
export function RiskChip({ risk, compact }: { risk: RiskClass; compact?: boolean }) {
  const t = useT(kitMessages)
  const text = t(RISK_KEY[risk])
  const name = t('kit.risk.label', { code: risk, text })
  return (
    <span
      className="kit-chip-risk"
      data-risk={risk.toLowerCase()}
      data-compact={compact ? '' : undefined}
      {...(compact ? { role: 'img', 'aria-label': name, title: name } : {})}
    >
      <b className="kit-chip-risk-code" aria-hidden={compact ? 'true' : undefined}>
        {risk}
      </b>
      {!compact && <span className="kit-chip-risk-text">{text}</span>}
    </span>
  )
}

export type ActorKind = 'human' | 'agent' | 'rule'

// Who did it (ds.css .actor): a household member (their initial, a or b colour), the agent
// («Claude · Ноутбук Анны») or a rule.
export function ActorChip({
  kind,
  name,
  member = 'a',
}: {
  kind: ActorKind
  name: string
  member?: 'a' | 'b'
}) {
  const t = useT(kitMessages)
  const label =
    kind === 'agent' ? t('kit.actor.agent') : kind === 'rule' ? t('kit.actor.rule') : undefined
  return (
    <span
      className="kit-chip-actor"
      data-actor={kind}
      data-member={kind === 'human' ? member : undefined}
    >
      <span className="kit-chip-actor-icon" aria-hidden="true">
        {kind === 'agent' ? (
          <Icon name="spark" size={11} />
        ) : kind === 'rule' ? (
          <Icon name="rule" size={11} />
        ) : (
          (name.trim()[0] ?? '?').toLocaleUpperCase()
        )}
      </span>
      {label && <span className="kit-chip-sr-only">{`${label}: `}</span>}
      <span className="kit-chip-actor-name">{name}</span>
    </span>
  )
}
