import './LineChart.css'
import { type PointerEvent, useEffect, useId, useState } from 'react'

export interface ChartPoint {
  date: string
  value: number
}

// The viewBox follows the rendered width (1 unit = 1 CSS px), so the 11px axis text stays 11px on a
// phone instead of shrinking with a fixed-width viewBox.
const FALLBACK_W = 720
const H = 220
// Advance of one 11px monospace character, and the gap between a y label and the plot.
const CHAR_W = 6.8
const LABEL_GAP = 6

// niceTicks covers [lo, hi] with about `count` evenly spaced round values (1, 2, 2.5 or 5 × 10ⁿ).
// The first is ≤ lo and the last ≥ hi, so the domain they span holds every point: ticks padded by
// a percentage were odd numbers with cents, and the line could run past the top label.
// minStep (when > 0) is the finest step allowed.
export function niceTicks(lo: number, hi: number, count = 4, minStep = 0): number[] {
  if (!(hi > lo)) hi = lo + 1
  const raw = Math.max((hi - lo) / Math.max(1, count - 1), minStep)
  const mag = 10 ** Math.floor(Math.log10(raw))
  const step = ([1, 2, 2.5, 5, 10].find((m) => m * mag >= raw) ?? 10) * mag
  const first = Math.floor(lo / step) * step
  const last = Math.ceil(hi / step) * step
  const out: number[] = []
  // Rounded to the step's precision so 0.1 + 0.2 never prints as 0.30000000000000004.
  const digits = Math.max(0, -Math.floor(Math.log10(step)) + 1)
  for (let v = first; v <= last + step / 2; v += step) out.push(Number(v.toFixed(digits)))
  return out
}

// axisTicks is niceTicks with a step coarse enough that no two labels read the same: a flat zero
// line made 0 / 0,50 / 1, which a whole-euro format printed as «0 €», «1 €», «1 €».
export function axisTicks(lo: number, hi: number, format: (v: number) => string): number[] {
  let ticks = niceTicks(lo, hi)
  for (let i = 0; i < 8; i++) {
    const labels = ticks.map(format)
    if (new Set(labels).size === labels.length) break
    const step = (ticks[1] ?? 0) - (ticks[0] ?? 0)
    ticks = niceTicks(lo, hi, 4, step * 2)
  }
  return ticks
}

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

// One series over time: a 2px line, a recessive zero line and an optional dashed threshold, with a
// crosshair and tooltip on hover (dataviz skill: single series, no legend, the title names it).
// compare is the same series in another scenario («как есть» beside «без поступлений»): a dashed,
// muted line under the main one, its value in the tip under compareLabel.
export function LineChart({
  points,
  label,
  formatValue,
  formatTick = formatValue,
  formatDate,
  threshold,
  thresholdLabel,
  compare,
  compareLabel,
  testId,
}: {
  points: ChartPoint[]
  // Same dates as points.
  compare?: ChartPoint[] | undefined
  compareLabel?: string | undefined
  label: string
  formatValue: (v: number) => string
  // The y axis labels (round values); formatValue when absent.
  formatTick?: ((v: number) => string) | undefined
  formatDate: (d: string) => string
  threshold?: number | undefined
  thresholdLabel?: string | undefined
  testId?: string
}) {
  const [hover, setHover] = useState<number | null>(null)
  const titleId = useId()
  const [ref, measured] = useWidth()
  if (points.length === 0) return null
  const W = measured > 0 ? measured : FALLBACK_W
  const values = [...points, ...(compare ?? [])].map((p) => p.value)
  const ticks = axisTicks(
    Math.min(0, ...values, threshold ?? 0),
    Math.max(0, ...values, threshold ?? 0),
    formatTick,
  )
  const lo = ticks[0] ?? 0
  const hi = ticks[ticks.length - 1] ?? 1
  // Wide enough for the longest y label («−12 345 €»), so none is clipped at the left edge.
  const longest = Math.max(...ticks.map((v) => formatTick(v).length))
  const PAD = { top: 12, right: 12, bottom: 24, left: Math.ceil(longest * CHAR_W) + LABEL_GAP + 4 }
  const iw = W - PAD.left - PAD.right
  const ih = H - PAD.top - PAD.bottom
  const x = (i: number) =>
    PAD.left + (points.length === 1 ? iw / 2 : (i / (points.length - 1)) * iw)
  const y = (v: number) => PAD.top + ((hi - v) / (hi - lo)) * ih
  const line = (list: ChartPoint[]) =>
    list.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(p.value).toFixed(1)}`).join('')
  const path = line(points)
  const labelsAt = [
    { pos: 'start', i: 0, anchor: 'start' },
    { pos: 'mid', i: Math.floor((points.length - 1) / 2), anchor: 'middle' },
    { pos: 'end', i: points.length - 1, anchor: 'end' },
  ] as const

  function onMove(e: PointerEvent<SVGSVGElement>) {
    const rect = e.currentTarget.getBoundingClientRect()
    if (rect.width === 0) return
    const px = ((e.clientX - rect.left) / rect.width) * W
    const i = Math.round(((px - PAD.left) / iw) * (points.length - 1))
    setHover(Math.max(0, Math.min(points.length - 1, i)))
  }
  const h = hover === null ? null : points[hover]
  return (
    <figure className="fc-chart" data-testid={testId} ref={ref}>
      <svg
        viewBox={`0 0 ${W} ${H}`}
        role="img"
        aria-labelledby={titleId}
        onPointerMove={onMove}
        onPointerLeave={() => setHover(null)}
      >
        <title id={titleId}>{label}</title>
        {ticks.map((v) => (
          <g key={v}>
            <line className="fc-grid" x1={PAD.left} x2={W - PAD.right} y1={y(v)} y2={y(v)} />
            <text className="fc-axis" x={PAD.left - LABEL_GAP} y={y(v) + 4} textAnchor="end">
              {formatTick(v)}
            </text>
          </g>
        ))}
        {lo < 0 && hi > 0 && (
          <line className="fc-zero" x1={PAD.left} x2={W - PAD.right} y1={y(0)} y2={y(0)} />
        )}
        {threshold !== undefined && threshold !== 0 && (
          <g>
            <line
              className="fc-threshold"
              x1={PAD.left}
              x2={W - PAD.right}
              y1={y(threshold)}
              y2={y(threshold)}
            />
            {thresholdLabel && (
              <text className="fc-axis" x={W - PAD.right} y={y(threshold) - 4} textAnchor="end">
                {thresholdLabel}
              </text>
            )}
          </g>
        )}
        {compare && compare.length === points.length && (
          <path className="fc-line-alt" d={line(compare)} data-testid="chart-compare" />
        )}
        <path className="fc-line" d={path} />
        {labelsAt.map((l) => (
          <text key={l.pos} className="fc-axis" x={x(l.i)} y={H - 6} textAnchor={l.anchor}>
            {formatDate(points[l.i]?.date ?? '')}
          </text>
        ))}
        {h && hover !== null && (
          <g>
            <line
              className="fc-cross"
              x1={x(hover)}
              x2={x(hover)}
              y1={PAD.top}
              y2={H - PAD.bottom}
            />
            <circle className="fc-dot" cx={x(hover)} cy={y(h.value)} r={4} />
          </g>
        )}
      </svg>
      {h && hover !== null && (
        <div
          className="fc-tip"
          role="status"
          // Kept inside the chart: pinned to the start near the left edge, to the end near the right.
          style={tipStyle(x(hover) / W)}
          data-testid={testId ? `${testId}-tip` : undefined}
        >
          <span className="muted xsmall">{formatDate(h.date)}</span>
          <span className="num">{formatValue(h.value)}</span>
          {compare?.[hover] && compareLabel && (
            <span className="muted xsmall num">
              {compareLabel}: {formatValue(compare[hover].value)}
            </span>
          )}
        </div>
      )}
    </figure>
  )
}

function tipStyle(at: number) {
  const left = `${at * 100}%`
  if (at < 0.25) return { left, transform: 'translateX(-12px)' }
  if (at > 0.75) return { left, transform: 'translateX(calc(-100% + 12px))' }
  return { left }
}
