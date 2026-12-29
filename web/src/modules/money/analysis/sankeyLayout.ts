// Hand-rolled Sankey layout (no chart library in package.json): nodes stacked per column on one
// common scale, bands as cubic ribbons whose ends stack in the order of the nodes they connect, so
// bands never cross at a node. Pure, so it is unit-tested without a DOM.

export interface LayoutNodeIn {
  id: string
  column: number
  value: number
}

export interface LayoutLinkIn {
  source: string
  target: string
  value: number
}

export interface LayoutNode extends LayoutNodeIn {
  x: number
  y: number
  // Its width: nodeWidth, or midWidth for a column between the first and the last.
  w: number
  h: number
}

export interface LayoutLink extends LayoutLinkIn {
  // The band's top edge at the source (sy) and the target (ty), its thickness w.
  sy: number
  ty: number
  w: number
  path: string
}

export interface Layout {
  nodes: LayoutNode[]
  links: LayoutLink[]
  columns: number
  width: number
  height: number
}

export interface LayoutOptions {
  width: number
  height: number
  nodeWidth?: number
  gap?: number
  // Room kept free on the right for the last column's labels, and on the left for the first's.
  rightLabel?: number
  leftLabel?: number
  // The width of a node between the first and the last column: a box its label fits in.
  midWidth?: number
  minHeight?: number
}

export function layoutSankey(
  nodesIn: readonly LayoutNodeIn[],
  linksIn: readonly LayoutLinkIn[],
  opts: LayoutOptions,
): Layout {
  const nodeW = opts.nodeWidth ?? 10
  const gap = opts.gap ?? 10
  const minH = opts.minHeight ?? 2
  const rightLabel = opts.rightLabel ?? 0
  const leftLabel = opts.leftLabel ?? 0
  const midW = opts.midWidth ?? nodeW
  const { width, height } = opts
  const columns = nodesIn.reduce((m, n) => Math.max(m, n.column + 1), 0)
  const byCol: LayoutNodeIn[][] = Array.from({ length: columns }, () => [])
  for (const n of nodesIn) byCol[n.column]?.push(n)
  // One scale for every column: the fullest column fills the height.
  let scale = Number.POSITIVE_INFINITY
  for (const col of byCol) {
    const total = col.reduce((s, n) => s + n.value, 0)
    if (total <= 0) continue
    scale = Math.min(scale, Math.max(1, height - gap * (col.length - 1)) / total)
  }
  if (!Number.isFinite(scale)) scale = 0
  // Columns sit between the label rooms with equal room for the bands between them.
  const colW = (c: number) => (c > 0 && c < columns - 1 ? midW : nodeW)
  const colX: number[] = []
  {
    let widths = 0
    for (let c = 0; c < columns; c++) widths += colW(c)
    const plotW = Math.max(widths, width - rightLabel - leftLabel)
    const band = columns > 1 ? (plotW - widths) / (columns - 1) : 0
    let x = leftLabel
    for (let c = 0; c < columns; c++) {
      colX.push(x)
      x += colW(c) + band
    }
  }
  const nodes = new Map<string, LayoutNode>()
  const order: LayoutNode[] = []
  byCol.forEach((col, c) => {
    const hs = col.map((n) => Math.max(minH, n.value * scale))
    const used = hs.reduce((s, h) => s + h, 0) + gap * Math.max(0, col.length - 1)
    let y = Math.max(0, (height - used) / 2)
    col.forEach((n, i) => {
      const h = hs[i] ?? minH
      const ln: LayoutNode = { ...n, x: colX[c] ?? 0, y, w: colW(c), h }
      nodes.set(n.id, ln)
      order.push(ln)
      y += h + gap
    })
  })
  const outOff = new Map<string, number>()
  const inOff = new Map<string, number>()
  const valid = linksIn.filter((l) => nodes.has(l.source) && nodes.has(l.target) && l.value > 0)
  // Stack band ends in the order of the far end's position, so bands leave and arrive untangled.
  const bySource = [...valid].sort(
    (a, b) => (nodes.get(a.target)?.y ?? 0) - (nodes.get(b.target)?.y ?? 0),
  )
  const sy = new Map<LayoutLinkIn, number>()
  for (const l of bySource) {
    const s = nodes.get(l.source) as LayoutNode
    const off = outOff.get(l.source) ?? 0
    sy.set(l, s.y + off)
    outOff.set(l.source, off + l.value * scale)
  }
  const byTarget = [...valid].sort(
    (a, b) => (nodes.get(a.source)?.y ?? 0) - (nodes.get(b.source)?.y ?? 0),
  )
  const ty = new Map<LayoutLinkIn, number>()
  for (const l of byTarget) {
    const t = nodes.get(l.target) as LayoutNode
    const off = inOff.get(l.target) ?? 0
    ty.set(l, t.y + off)
    inOff.set(l.target, off + l.value * scale)
  }
  const links: LayoutLink[] = valid.map((l) => {
    const s = nodes.get(l.source) as LayoutNode
    const t = nodes.get(l.target) as LayoutNode
    const w = Math.max(1, l.value * scale)
    const a = sy.get(l) ?? s.y
    const b = ty.get(l) ?? t.y
    const x0 = s.x + s.w
    const x1 = t.x
    const xm = (x0 + x1) / 2
    const f = (v: number) => Math.round(v * 10) / 10
    const path =
      `M${f(x0)},${f(a)}C${f(xm)},${f(a)} ${f(xm)},${f(b)} ${f(x1)},${f(b)}` +
      `L${f(x1)},${f(b + w)}C${f(xm)},${f(b + w)} ${f(xm)},${f(a + w)} ${f(x0)},${f(a + w)}Z`
    return { ...l, sy: a, ty: b, w, path }
  })
  return { nodes: order, links, columns, width, height }
}

// spreadLabels places labels of the given heights as near their wanted tops as they go without
// overlapping, inside [lo, hi]: pushed down past the one above, then back up from the bottom when
// the last runs out of room. In the order given (a column's nodes, top to bottom).
export function spreadLabels(
  wanted: readonly { top: number; h: number }[],
  lo: number,
  hi: number,
  gap = 2,
): number[] {
  const tops: number[] = []
  let next = lo
  for (const l of wanted) {
    const top = Math.max(l.top, next)
    tops.push(top)
    next = top + l.h + gap
  }
  let limit = hi
  for (let i = tops.length - 1; i >= 0; i--) {
    const h = wanted[i]?.h ?? 0
    const top = Math.min(tops[i] ?? 0, limit - h)
    tops[i] = Math.max(lo, top)
    limit = top - gap
  }
  return tops
}
