import type { CSSProperties, ReactNode } from 'react'
import './KpiStrip.css'

export interface Kpi {
  id: string
  label: ReactNode
  // Usually an <Amount>.
  value: ReactNode
  sub?: ReactNode
  tone?: 'positive' | 'danger' | 'warn'
  // The figure's label, value and sub-line together, for a test or an e2e check.
  testId?: string
}

// A row of key figures over a page (ds.css .kpis): a description list, label then value; two
// columns when its own width is narrow (a phone, or beside a docked drawer). columns caps the figures per row (a narrow column lays four out 2×2, so
// the amounts are not cut). A label names a group around the list: role=group on the <dl> itself
// would replace its list semantics, and its terms would be left without a list (axe: dlitem).
export function KpiStrip({
  items,
  label,
  columns = 4,
}: {
  items: readonly Kpi[]
  label?: string
  columns?: number
}) {
  const style = { '--cols': Math.max(1, Math.min(items.length, columns)) } as CSSProperties
  const list = (
    <dl className="kit-kpi-strip-strip" style={style}>
      {items.map((k) => (
        <div key={k.id} className="kit-kpi-strip-kpi" data-testid={k.testId}>
          <dt className="kit-kpi-strip-label">{k.label}</dt>
          <dd className="kit-kpi-strip-value" data-tone={k.tone}>
            {k.value}
          </dd>
          {k.sub && <dd className="kit-kpi-strip-sub">{k.sub}</dd>}
        </div>
      ))}
    </dl>
  )
  // The wrapper is the container the strip measures itself against: beside a docked drawer the
  // page is narrow on a wide window, and a viewport query would keep four cut-off columns.
  return label ? (
    // biome-ignore lint/a11y/useSemanticElements: a fieldset is for form controls, these are figures.
    <div className="kit-kpi-strip" role="group" aria-label={label}>
      {list}
    </div>
  ) : (
    <div className="kit-kpi-strip">{list}</div>
  )
}
