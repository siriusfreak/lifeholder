import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { axisTicks, LineChart, niceTicks } from './LineChart.tsx'

const money = (v: number) =>
  `${v < 0 ? '−' : ''}${Math.abs(v)
    .toFixed(2)
    .replace('.', ',')
    .replace(/\B(?=(\d{3})+(?!\d))/g, ' ')} €`

const points = Array.from({ length: 10 }, (_, i) => ({
  date: `2026-11-${String(20 + i).padStart(2, '0')}`,
  value: -12345.68 + i * 3000,
}))

describe('LineChart', () => {
  it('leaves room for the longest y label and keeps the tooltip inside', () => {
    const { container } = render(
      <LineChart
        points={points}
        label="Balance"
        formatValue={money}
        formatDate={(d) => d.slice(5)}
        testId="chart"
      />,
    )
    const yLabels = [...container.querySelectorAll('text.fc-axis[text-anchor="end"]')].filter(
      (el) => el.textContent?.includes('€'),
    )
    expect(yLabels.length).toBeGreaterThan(0)
    for (const el of yLabels) {
      // 11px monospace: about 6.8 units a character; the label ends at x and must start at ≥ 0.
      const x = Number(el.getAttribute('x'))
      expect(x - (el.textContent?.length ?? 0) * 6.8).toBeGreaterThanOrEqual(0)
    }
    const svg = container.querySelector('svg') as SVGSVGElement
    svg.getBoundingClientRect = () => ({ left: 0, width: 720 }) as DOMRect
    fireEvent.pointerMove(svg, { clientX: 719 })
    expect(screen.getByTestId('chart-tip').style.transform).toContain('-100%')
    fireEvent.pointerMove(svg, { clientX: 1 })
    expect(screen.getByTestId('chart-tip').style.transform).toBe('translateX(-12px)')
  })

  it('puts y ticks on round values that cover every point', () => {
    expect(niceTicks(0, 22000)).toEqual([0, 10000, 20000, 30000])
    expect(niceTicks(-12345.68, 14654.32)).toEqual([-20000, -10000, 0, 10000, 20000])
    expect(niceTicks(0, 1)).toEqual([0, 0.5, 1])
    const t = niceTicks(115.53, 21890.4)
    expect(t[0]).toBeLessThanOrEqual(115.53)
    expect(t.at(-1)).toBeGreaterThanOrEqual(21890.4)
    for (const v of t) expect(Number.isInteger(v)).toBe(true)
    expect(niceTicks(0, 1, 4, 1)).toEqual([0, 1])
  })

  it('never prints one y label twice', () => {
    // Whole euros (the net-worth chart) and cents (the forecast) over a flat zero line.
    const whole = (v: number) => `${Math.round(v)} €`
    expect(axisTicks(0, 0, whole)).toEqual([0, 1])
    expect(axisTicks(-0.4, 0, whole).map(whole)).toEqual(['-1 €', '0 €'])
    expect(axisTicks(0, 0, money)).toEqual([0, 0.5, 1])
    expect(axisTicks(0, 22000, money)).toEqual([0, 10000, 20000, 30000])

    const { container } = render(
      <LineChart
        points={[
          { date: '2026-01-01', value: 0 },
          { date: '2026-02-01', value: 0 },
        ]}
        label="Net worth"
        formatValue={whole}
        formatDate={(d) => d}
      />,
    )
    const labels = [...container.querySelectorAll('text.fc-axis[text-anchor="end"]')]
      .map((el) => el.textContent)
      .filter((l) => l?.includes('€'))
    expect(labels).toEqual(['0 €', '1 €'])
  })
})
