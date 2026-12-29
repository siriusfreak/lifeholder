import type { ReactNode } from 'react'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import type { RiskClass } from './Chip.tsx'
import { kitMessages } from './messages.ts'
import './ToolCallRow.css'
import { intlLocale } from '../../i18n/format.ts'

export type ToolCallState = 'running' | 'done' | 'failed'

export interface ToolCallRowProps {
  // The tool's name as the agent called it (plan_transactions_edit), mono.
  name: string
  // What it was given or what came back, short («4 строки», «Muster GmbH»).
  detail?: string
  state: ToolCallState
  risk?: RiskClass
  durationMs?: number
  // More about the call (its arguments); the row then opens and closes.
  children?: ReactNode
}

// One tool call of an agent's turn (agents/agent-panel.html, agent-hub.html «Вызовы»): state,
// name, detail, the class it ran under and how long it took.
export function ToolCallRow({ name, detail, state, risk, durationMs, children }: ToolCallRowProps) {
  const t = useT(kitMessages)
  const { locale } = useLocale()
  const secs =
    durationMs === undefined
      ? undefined
      : new Intl.NumberFormat(intlLocale(locale), {
          maximumFractionDigits: 1,
          minimumFractionDigits: 1,
        }).format(durationMs / 1000)
  const head = (
    <>
      <span className="kit-tool-call-row-state" data-state={state}>
        {state === 'running' ? (
          <span className="kit-tool-call-row-spin" aria-hidden="true" />
        ) : (
          <Icon name={state === 'failed' ? 'alert' : 'check'} size={14} />
        )}
        <span className="kit-tool-call-row-sr">{t(`kit.tool.${state}`)}</span>
      </span>
      <code className="kit-tool-call-row-name">{name}</code>
      {detail && <span className="kit-tool-call-row-detail">{detail}</span>}
      <span className="kit-tool-call-row-end">
        {risk && <b className="kit-tool-call-row-risk">{risk}</b>}
        {secs !== undefined && <span className="kit-tool-call-row-time">{secs} s</span>}
      </span>
    </>
  )
  if (!children) {
    return (
      <div className="kit-tool-call-row" data-state={state}>
        {head}
      </div>
    )
  }
  return (
    <details className="kit-tool-call-row-details">
      <summary className="kit-tool-call-row" data-state={state}>
        {head}
        <span className="kit-tool-call-row-chevron" aria-hidden="true">
          <Icon name="chevronDown" size={14} />
        </span>
      </summary>
      <div className="kit-tool-call-row-body">{children}</div>
    </details>
  )
}
