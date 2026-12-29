import { useId } from 'react'
import {
  Area,
  ComposedChart,
  Line,
  ReferenceDot,
  ResponsiveContainer,
  XAxis,
  YAxis,
} from 'recharts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { kitMessages } from './messages.ts'
import './Sparkline.css'

export interface SparkPoint {
  // YYYY-MM-DD.
  date: string
  value: number
}

export interface SparklineProps {
  points: readonly SparkPoint[]
  // What the line shows, for the figure's name («Остаток на счетах, прогноз на 60 дней»).
  label: string
  // The point that is today: before it the line is the past (filled), after it the forecast
  // (dashed). Default the first point (all forecast).
  nowIndex?: number
  // A point to mark (the forecast's low).
  markIndex?: number
  formatValue: (v: number) => string
  formatDate: (date: string) => string
  height?: number
}

interface Row {
  date: string
  past: number | null
  future: number | null
}

export function sparkRows(points: readonly SparkPoint[], nowIndex: number): Row[] {
  return points.map((p, i) => ({
    date: p.date,
    past: i <= nowIndex ? p.value : null,
    future: i >= nowIndex ? p.value : null,
  }))
}

// A small line of a balance over time (shell/shell-home.html «Остаток на счетах»): the past
// filled, the forecast dashed, today a dot, the low a ring. Recharts (owner decision fe-charts,
// ARCH-V2: loaded lazily, colours from the tokens); a figure with the numbers as a table one
// click away, so the picture is never the only way to read them.
export function Sparkline({
  points,
  label,
  nowIndex = 0,
  markIndex,
  formatValue,
  formatDate,
  height = 96,
}: SparklineProps) {
  const t = useT(kitMessages)
  const id = useId()
  const rows = sparkRows(points, nowIndex)
  const now = points[nowIndex]
  const mark = markIndex === undefined ? undefined : points[markIndex]
  return (
    <figure className="kit-sparkline" aria-labelledby={`${id}-c`}>
      <figcaption id={`${id}-c`} className="kit-sparkline-caption">
        {label}
      </figcaption>
      <div className="kit-sparkline-chart" aria-hidden="true">
        <ResponsiveContainer width="100%" height={height} initialDimension={{ width: 320, height }}>
          <ComposedChart
            data={rows}
            margin={{ top: 6, right: 6, bottom: 2, left: 6 }}
            accessibilityLayer={false}
          >
            <XAxis dataKey="date" hide />
            <YAxis hide domain={['dataMin', 'dataMax']} />
            <Area
              className="kit-sparkline-past"
              dataKey="past"
              type="monotone"
              stroke="currentColor"
              fill="currentColor"
              isAnimationActive={false}
              connectNulls={false}
            />
            <Line
              className="kit-sparkline-future"
              dataKey="future"
              type="monotone"
              stroke="currentColor"
              strokeDasharray="4 4"
              dot={false}
              isAnimationActive={false}
              connectNulls={false}
            />
            {now && (
              <ReferenceDot
                className="kit-sparkline-now"
                x={now.date}
                y={now.value}
                r={4}
                stroke="none"
                fill="currentColor"
              />
            )}
            {mark && (
              <ReferenceDot
                className="kit-sparkline-mark"
                x={mark.date}
                y={mark.value}
                r={5}
                fill="none"
                stroke="currentColor"
                strokeWidth={2}
              />
            )}
          </ComposedChart>
        </ResponsiveContainer>
      </div>
      <details className="kit-sparkline-table">
        <summary className="kit-sparkline-summary">{t('kit.chart.table')}</summary>
        <table className="kit-sparkline-grid">
          <thead>
            <tr>
              <th scope="col">{t('kit.chart.date')}</th>
              <th scope="col">{t('kit.chart.value')}</th>
            </tr>
          </thead>
          <tbody>
            {points.map((p) => (
              <tr key={p.date}>
                <td>{formatDate(p.date)}</td>
                <td className="kit-sparkline-num">{formatValue(p.value)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </figure>
  )
}
