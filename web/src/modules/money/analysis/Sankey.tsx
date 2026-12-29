import { type PointerEvent, useEffect, useId, useMemo, useState } from 'react'
import { type LayoutNode, layoutSankey, spreadLabels } from './sankeyLayout.ts'

export interface SankeyNodeView {
  id: string
  kind: string
  column: number
  value: number
  label: string
}

export interface SankeyLinkView {
  source: string
  target: string
  value: number
}

const NODE_W = 10
const CHAR_W = 6.4 // advance of one 11px character
const LINE_H = 14
const FALLBACK_W = 720
// MIN_W is the narrowest the chart is drawn: below it labels overlap the bands and amounts are
// cut to a few letters, so a phone scrolls the chart sideways instead of squeezing it.
export const MIN_W = 560

function useWidth() {
  const [el, setEl] = useState<HTMLElement | null>(null)
  const [width, setWidth] = useState(0)
  useEffect(() => {
    if (!el) return
    const measure = () => setWidth(Math.round(el.getBoundingClientRect().width))
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [el])
  return [setEl, width] as const
}

function clip(s: string, chars: number): string {
  return s.length <= chars ? s : `${s.slice(0, Math.max(1, chars - 1))}…`
}

type Hover = { link: number } | { node: string } | null

export type ShareBase = 'income' | 'gross'

// tipShare is what a hovered band or node is a share of. Income is what flows into «all money»;
// the payroll part of a year (gross pay → salary → taxes, social, net paid elsewhere) sits upstream
// of it and is larger than income, so it is measured against all gross pay instead. A node is
// payroll when it is gross pay or everything flowing into it comes from payroll nodes; a band is
// payroll when it leaves a payroll node. null: nothing to compare with.
export function tipShare(
  nodes: readonly SankeyNodeView[],
  links: readonly SankeyLinkView[],
  hover: Hover,
): { share: number; of: ShareBase } | null {
  if (!hover) return null
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const kindOf = (id: string) => byId.get(id)?.kind ?? ''
  const income = links.filter((l) => kindOf(l.target) === 'hub').reduce((s, l) => s + l.value, 0)
  const gross = nodes.filter((n) => n.kind === 'gross').reduce((s, n) => s + n.value, 0)
  const payroll = new Set(nodes.filter((n) => n.kind === 'gross').map((n) => n.id))
  for (let grew = true; grew; ) {
    grew = false
    for (const n of nodes) {
      if (payroll.has(n.id) || n.kind === 'hub') continue
      const into = links.filter((l) => l.target === n.id)
      if (into.length > 0 && into.every((l) => payroll.has(l.source))) {
        payroll.add(n.id)
        grew = true
      }
    }
  }
  const share = (v: number, inPayroll: boolean) =>
    inPayroll
      ? gross > 0
        ? { share: v / gross, of: 'gross' as const }
        : null
      : income > 0
        ? { share: v / income, of: 'income' as const }
        : null
  if ('link' in hover) {
    const l = links[hover.link]
    return l ? share(l.value, payroll.has(l.source)) : null
  }
  const n = byId.get(hover.node)
  // «All money» itself is all of the income: no share.
  if (!n || n.kind === 'hub') return null
  return share(n.value, payroll.has(n.id))
}

// The period's money flow. Bands take the colour of the side that is not «all money» (income in
// teal, spending neutral, invested, kept and shares green, deductions blue, reserves amber); text stays in
// text tokens. Hover (or focus) shows a band's or node's amount and its share (tipShare); the same data
// is in the table below the chart.
export function Sankey({
  nodes,
  links,
  label,
  formatValue,
  formatShare,
  scrollHint,
  testId,
}: {
  nodes: readonly SankeyNodeView[]
  links: readonly SankeyLinkView[]
  label: string
  formatValue: (v: number) => string
  formatShare: (v: number, of: ShareBase) => string
  // scrollHint is said under the chart when it is wider than the screen and scrolls sideways.
  scrollHint?: string
  testId?: string
}) {
  const [ref, measured] = useWidth()
  const [hover, setHover] = useState<Hover>(null)
  const [pos, setPos] = useState<{ x: number; y: number }>({ x: 0, y: 0 })
  const titleId = useId()
  const W = Math.max(MIN_W, measured > 0 ? measured : FALLBACK_W)
  const scrolls = measured > 0 && measured < MIN_W
  const narrow = W < 640
  // Labels sit outside the bands (money-analysis.html): the first column's on the left, the
  // last column's on the right, a middle column's inside its box.
  const rightLabel = narrow ? 118 : 190
  const leftLabel = narrow ? 92 : 150
  const perCol = new Map<number, number>()
  for (const n of nodes) perCol.set(n.column, (perCol.get(n.column) ?? 0) + 1)
  const maxPerCol = Math.max(1, ...perCol.values())
  const columns = perCol.size
  const midWidth =
    columns > 2
      ? Math.round(
          Math.min(narrow ? 76 : 120, ((W - leftLabel - rightLabel) / (columns - 1)) * 0.45),
        )
      : NODE_W
  const H = Math.min(560, Math.max(220, maxPerCol * (narrow ? 40 : 44)))
  const layout = useMemo(
    () =>
      layoutSankey(nodes, links, {
        width: W,
        height: H,
        nodeWidth: NODE_W,
        gap: 12,
        rightLabel,
        leftLabel,
        midWidth,
      }),
    [nodes, links, W, H, rightLabel, leftLabel, midWidth],
  )
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const kindOf = (id: string) => byId.get(id)?.kind ?? ''
  const bandKind = (l: SankeyLinkView) =>
    kindOf(l.target) === 'hub' ? kindOf(l.source) : kindOf(l.target)
  const last = layout.columns - 1
  const move = (e: PointerEvent) => {
    const r = (e.currentTarget as Element).getBoundingClientRect()
    setPos({ x: e.clientX - r.left, y: e.clientY - r.top })
  }
  let tip: { title: string; value: number } | null = null
  if (hover && 'link' in hover) {
    const l = links[hover.link]
    if (l) {
      tip = {
        title: `${byId.get(l.source)?.label ?? ''} → ${byId.get(l.target)?.label ?? ''}`,
        value: l.value,
      }
    }
  } else if (hover && 'node' in hover) {
    const n = byId.get(hover.node)
    if (n) tip = { title: n.label, value: n.value }
  }
  const share = tipShare(nodes, links, hover)
  const active = (l: SankeyLinkView, i: number) =>
    !hover ||
    ('link' in hover && hover.link === i) ||
    ('node' in hover && (hover.node === l.source || hover.node === l.target))

  // The outer columns label every node, spread apart so small ones do not overlap; a middle
  // node's box holds its own label, or it goes above a box too thin for it.
  const outer = (column: number, lines: (n: LayoutNode) => number) => {
    const col = layout.nodes.filter((n) => n.column === column)
    const hs = col.map((n) => lines(n) * LINE_H)
    const tops = spreadLabels(
      col.map((n, i) => ({ top: n.y + n.h / 2 - (hs[i] ?? 0) / 2, h: hs[i] ?? 0 })),
      0,
      H,
    )
    return new Map(col.map((n, i) => [n.id, tops[i] ?? n.y]))
  }
  const firstTwo = (n: LayoutNode) => n.h >= 26
  const firstTops = outer(0, (n) => (firstTwo(n) ? 2 : 1))
  // The last column: «name amount» on one line when it fits, the amount under the name if not.
  const lastRoom = Math.floor((rightLabel - 8) / CHAR_W)
  const lastOne = (n: LayoutNode) => {
    const v = byId.get(n.id)
    return !v || v.label.length + 1 + formatValue(v.value).length <= lastRoom
  }
  const lastTops = last > 0 ? outer(last, (n) => (lastOne(n) ? 1 : 2)) : new Map<string, number>()

  const labelFor = (n: LayoutNode) => {
    const v = byId.get(n.id)
    if (!v) return null
    const amount = formatValue(v.value)
    if (n.column === last && last > 0) {
      const x = n.x + n.w + 6
      const top = lastTops.get(n.id) ?? n.y
      const one = lastOne(n)
      return (
        <text key={`l-${n.id}`} x={x} y={top + LINE_H - 3} className="sk-label">
          <tspan>{one ? v.label : clip(v.label, lastRoom)}</tspan>
          {one ? (
            <tspan className="sk-amount"> {amount}</tspan>
          ) : (
            <tspan x={x} dy={LINE_H} className="sk-amount">
              {clip(amount, lastRoom)}
            </tspan>
          )}
        </text>
      )
    }
    if (n.column === 0) {
      const x = n.x - 6
      const chars = Math.floor((leftLabel - 8) / CHAR_W)
      const top = firstTops.get(n.id) ?? n.y
      return (
        <text key={`l-${n.id}`} x={x} y={top + LINE_H - 3} textAnchor="end" className="sk-label">
          <tspan>{clip(v.label, chars)}</tspan>
          {firstTwo(n) && (
            <tspan x={x} dy={LINE_H} className="sk-amount">
              {amount}
            </tspan>
          )}
        </text>
      )
    }
    const cx = n.x + n.w / 2
    const chars = Math.floor((n.w - 8) / CHAR_W)
    if (n.h < LINE_H + 4) {
      // Too thin to hold a line: above the box, haloed over the bands.
      return (
        <text key={`l-${n.id}`} x={cx} y={n.y - 4} textAnchor="middle" className="sk-label sk-halo">
          {clip(v.label, Math.floor(n.w / CHAR_W) + 4)}
        </text>
      )
    }
    const two = n.h >= 2 * LINE_H + 6
    const cy = n.y + n.h / 2
    return (
      <text
        key={`l-${n.id}`}
        x={cx}
        y={two ? cy - 2 : cy + 4}
        textAnchor="middle"
        className="sk-label sk-mid-label"
      >
        <tspan>{clip(v.label, chars)}</tspan>
        {two && (
          <tspan x={cx} dy={LINE_H} className="sk-amount">
            {clip(amount, chars)}
          </tspan>
        )}
      </text>
    )
  }

  return (
    <>
      <figure className={`sk-figure${scrolls ? ' sk-scrolls' : ''}`} ref={ref} data-testid={testId}>
        <svg
          width={W}
          height={H}
          viewBox={`0 0 ${W} ${H}`}
          role="img"
          aria-labelledby={titleId}
          onPointerMove={move}
          onPointerLeave={() => setHover(null)}
        >
          <title id={titleId}>{label}</title>
          <g>
            {layout.links.map((l, i) => (
              <path
                key={`${l.source}-${l.target}`}
                d={l.path}
                className={`sk-band sk-k-${bandKind(l)}${active(l, i) ? '' : ' sk-dim'}`}
                data-testid="sankey-band"
                onPointerEnter={() => setHover({ link: i })}
              />
            ))}
          </g>
          <g>
            {layout.nodes.map((n) => (
              <rect
                key={n.id}
                x={n.x}
                y={n.y}
                width={n.w}
                height={n.h}
                rx={n.column > 0 && n.column < last ? 4 : 2}
                className={`sk-node${n.column > 0 && n.column < last ? ' sk-mid' : ''} sk-k-${kindOf(n.id)}`}
                data-testid={`sankey-node-${n.id}`}
                onPointerEnter={() => setHover({ node: n.id })}
              />
            ))}
          </g>
          <g>{layout.nodes.map(labelFor)}</g>
        </svg>
        {tip && (
          <div
            className="sk-tip"
            role="status"
            style={{
              left: Math.min(Math.max(8, pos.x + 12), Math.max(8, W - 220)),
              top: Math.max(0, pos.y - 56),
            }}
          >
            <div className="sk-tip-title">{tip.title}</div>
            <div className="sk-tip-value">
              {formatValue(tip.value)}
              {share && <span className="muted"> · {formatShare(share.share, share.of)}</span>}
            </div>
          </div>
        )}
      </figure>
      {scrolls && scrollHint && <p className="muted xsmall sk-hint">{scrollHint}</p>}
    </>
  )
}
