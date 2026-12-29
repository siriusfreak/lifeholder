import { describe, expect, it } from 'vitest'
import { layoutSankey, spreadLabels } from './sankeyLayout.ts'

const nodes = [
  { id: 'salary', column: 0, value: 3000 },
  { id: 'refunds', column: 0, value: 100 },
  { id: 'hub', column: 1, value: 3100 },
  { id: 'housing', column: 2, value: 1200 },
  { id: 'groceries', column: 2, value: 400 },
  { id: 'kept', column: 2, value: 1500 },
]
const links = [
  { source: 'salary', target: 'hub', value: 3000 },
  { source: 'refunds', target: 'hub', value: 100 },
  { source: 'hub', target: 'housing', value: 1200 },
  { source: 'hub', target: 'groceries', value: 400 },
  { source: 'hub', target: 'kept', value: 1500 },
]

describe('layoutSankey', () => {
  it('stacks nodes on one scale and keeps bands inside their nodes', () => {
    const l = layoutSankey(nodes, links, {
      width: 600,
      height: 300,
      nodeWidth: 10,
      gap: 10,
      rightLabel: 100,
    })
    expect(l.columns).toBe(3)
    const nodeMap = new Map(l.nodes.map((n) => [n.id, n]))
    const by = {
      get(id: string) {
        const n = nodeMap.get(id)
        if (!n) throw new Error(`no node ${id}`)
        return n
      },
    }
    const hub = by.get('hub')
    // The hub column has one node: the fullest column (3 nodes, 2 gaps) sets the scale.
    expect(hub.h).toBeCloseTo((3100 * (300 - 20)) / 3100, 5)
    expect(by.get('salary').x).toBe(0)
    expect(by.get('housing').x).toBeCloseTo(490, 5) // 600 − 100 label room − 10 node width
    for (const link of l.links) {
      const s = by.get(link.source)
      const t = by.get(link.target)
      expect(link.sy).toBeGreaterThanOrEqual(s.y - 1e-6)
      expect(link.sy + link.w).toBeLessThanOrEqual(s.y + s.h + 1e-6)
      expect(link.ty).toBeGreaterThanOrEqual(t.y - 1e-6)
      expect(link.ty + link.w).toBeLessThanOrEqual(t.y + t.h + 1e-6)
      expect(link.path).toMatch(/^M[\d.]+,[\d.]+C.+Z$/)
    }
    // Bands leaving the hub stack in the order of their targets.
    const out = l.links.filter((x) => x.source === 'hub').sort((a, b) => a.sy - b.sy)
    expect(out.map((x) => x.target)).toEqual(['housing', 'groceries', 'kept'])
  })

  it('ignores links to unknown nodes and survives empty input', () => {
    const l = layoutSankey([], [{ source: 'a', target: 'b', value: 1 }], {
      width: 300,
      height: 200,
    })
    expect(l.nodes).toHaveLength(0)
    expect(l.links).toHaveLength(0)
  })

  it('keeps label room on both sides and draws a middle column as a box', () => {
    const l = layoutSankey(nodes, links, {
      width: 600,
      height: 300,
      nodeWidth: 10,
      rightLabel: 100,
      leftLabel: 80,
      midWidth: 60,
    })
    const at = (id: string) => l.nodes.find((n) => n.id === id)
    expect(at('salary')).toMatchObject({ x: 80, w: 10 })
    // 600 − 100 − 80 = 420 for 10 + 60 + 10 of nodes and two equal band gaps of 170.
    expect(at('hub')).toMatchObject({ x: 260, w: 60 })
    expect(at('housing')).toMatchObject({ x: 490, w: 10 })
    // A band leaves the box at its right edge.
    expect(l.links.find((x) => x.source === 'hub')?.path).toMatch(/^M320,/)
  })
})

describe('spreadLabels', () => {
  it('keeps each label at its node unless that overlaps the one above', () => {
    expect(
      spreadLabels(
        [
          { top: 10, h: 14 },
          { top: 100, h: 14 },
        ],
        0,
        200,
      ),
    ).toEqual([10, 100])
    // Three thin nodes a few pixels apart: pushed down one line each.
    expect(
      spreadLabels(
        [
          { top: 50, h: 14 },
          { top: 52, h: 14 },
          { top: 54, h: 14 },
        ],
        0,
        200,
      ),
    ).toEqual([50, 66, 82])
  })

  it('moves them back up from the bottom when the last runs out of room', () => {
    expect(
      spreadLabels(
        [
          { top: 170, h: 14 },
          { top: 180, h: 14 },
          { top: 190, h: 14 },
        ],
        0,
        200,
      ),
    ).toEqual([154, 170, 186])
  })
})
