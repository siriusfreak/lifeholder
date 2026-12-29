import type { JsonObject, JsonValue } from '@bufbuild/protobuf'
import type { ReactNode } from 'react'
import s from './PlanLead.module.css'

// The part of a decision card a kind draws above the server's diff (DecisionKindDef.lead): what
// the plan does, one line per record, in the module's words. It reads the plan's params (the
// author's only; the spouse's card shows the server's diff alone), and whatever the agent wrote
// (a name) is plain text in full, never a link. Loaded with the first card of a kind that uses it.

export function paramObj(v: JsonValue | undefined): JsonObject | undefined {
  return v !== null && typeof v === 'object' && !Array.isArray(v) ? v : undefined
}

export function paramList(v: JsonValue | undefined): JsonObject[] {
  if (!Array.isArray(v)) return []
  const out: JsonObject[] = []
  for (const x of v) {
    const o = paramObj(x)
    if (o) out.push(o)
  }
  return out
}

export function paramStr(v: JsonValue | undefined): string {
  return typeof v === 'string' ? v : ''
}

export interface PlanLeadProps {
  // The section's name for assistive technology («Что изменится»).
  label: string
  items: readonly ReactNode[]
  note?: ReactNode
  testId?: string
}

export function PlanLead({ label, items, note, testId }: PlanLeadProps) {
  if (items.length === 0 && !note) return null
  return (
    <section className={s.lead} aria-label={label} data-testid={testId}>
      {items.length > 0 && (
        <ul className={s.list}>
          {items.map((x, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: the plan's lines in their stored order
            <li key={i}>{x}</li>
          ))}
        </ul>
      )}
      {note && <p className={s.note}>{note}</p>}
    </section>
  )
}
