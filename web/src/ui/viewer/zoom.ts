// Zoom and page state of the document viewer, kept in the URL (?page=3&zoom=w&rot=90) so a link or
// a reload opens the same view. Pure functions, unit-tested.

export type FitMode = 'fit-width' | 'fit-page'
export type ZoomValue = FitMode | number
export type Rotation = 0 | 90 | 180 | 270

export interface ViewState {
  page: number // 1-based
  zoom: ZoomValue
  rotation: Rotation
}

export const MIN_SCALE = 0.25
export const MAX_SCALE = 5
// The steps +/− walk through, like a browser's own zoom.
const STEPS = [0.25, 0.33, 0.5, 0.67, 0.75, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3, 4, 5]

export const DEFAULT_VIEW: ViewState = { page: 1, zoom: 'fit-width', rotation: 0 }

export function clampScale(s: number): number {
  if (!Number.isFinite(s)) return 1
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, s))
}

// "w" = fit width, "p" = fit page, "125" = 125 %.
export function zoomParam(z: ZoomValue): string | null {
  if (z === 'fit-width') return null
  if (z === 'fit-page') return 'p'
  return String(Math.round(z * 100))
}

export function parseZoom(v: string | null): ZoomValue {
  if (v === 'p') return 'fit-page'
  if (v === null || v === '' || v === 'w') return 'fit-width'
  const n = Number(v)
  if (!/^\d{1,3}$/.test(v) || !Number.isFinite(n) || n <= 0) return 'fit-width'
  return clampScale(n / 100)
}

export function parsePage(v: string | null): number {
  const n = Number(v)
  return v && /^\d{1,5}$/.test(v) && n >= 1 ? n : 1
}

export function parseRotation(v: string | null): Rotation {
  return v === '90' || v === '180' || v === '270' ? (Number(v) as Rotation) : 0
}

export function rotate(r: Rotation, delta: 90 | -90 = 90): Rotation {
  return ((((r + delta) % 360) + 360) % 360) as Rotation
}

// The scale a fit mode means for a page of width×height (already rotated, at scale 1) in a box.
export function fitScale(
  mode: FitMode,
  page: { width: number; height: number },
  box: { width: number; height: number },
): number {
  if (page.width <= 0 || page.height <= 0 || box.width <= 0) return 1
  const byWidth = box.width / page.width
  if (mode === 'fit-width' || box.height <= 0) return clampScale(byWidth)
  return clampScale(Math.min(byWidth, box.height / page.height))
}

// The next zoom step from the current effective scale.
export function stepZoom(current: number, dir: 1 | -1): number {
  if (dir === 1) return STEPS.find((s) => s > current + 0.001) ?? MAX_SCALE
  return [...STEPS].reverse().find((s) => s < current - 0.001) ?? MIN_SCALE
}

// Device pixels per CSS pixel for a canvas, capped so a big page never exceeds maxPixels (mobile
// browsers refuse or crash on huge canvases; large scans at high zoom get there quickly).
export function outputRatio(
  cssWidth: number,
  cssHeight: number,
  dpr: number,
  maxPixels = 16_000_000,
): number {
  const r = Math.max(1, dpr || 1)
  const px = cssWidth * cssHeight * r * r
  if (px <= maxPixels || px <= 0) return r
  return Math.max(0.25, Math.sqrt(maxPixels / (cssWidth * cssHeight)))
}

export type ViewerKind = 'pdf' | 'image' | 'text' | 'other'

export function viewerKind(mimeType: string): ViewerKind {
  const m = mimeType.toLowerCase()
  if (m === 'application/pdf') return 'pdf'
  if (m.startsWith('image/')) return 'image'
  if (m.startsWith('text/') || m === 'application/xml' || m === 'application/json') return 'text'
  return 'other'
}
