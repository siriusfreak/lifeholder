// Client-side edge crop for camera captures (§9.59): a photo of a receipt or letter on a table is
// cut to the paper before it is uploaded. Pure canvas code, no pdf.js: the brightness of the border
// is taken as the background, and the box is where enough pixels differ from it.

export interface Box {
  x: number
  y: number
  w: number
  h: number
}

// findBounds returns the document's box in a grayscale image (one byte per pixel, row-major), or
// null when no clear document stands out (then the photo is kept as it is).
export function findBounds(gray: ArrayLike<number>, width: number, height: number): Box | null {
  if (width < 8 || height < 8 || gray.length < width * height) return null
  const border: number[] = []
  for (let x = 0; x < width; x++) {
    border.push(gray[x] ?? 0, gray[(height - 1) * width + x] ?? 0)
  }
  for (let y = 0; y < height; y++) {
    border.push(gray[y * width] ?? 0, gray[y * width + width - 1] ?? 0)
  }
  border.sort((a, b) => a - b)
  const bg = border[Math.floor(border.length / 2)] ?? 0
  const delta = 40
  const rows = new Array<number>(height).fill(0)
  const cols = new Array<number>(width).fill(0)
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      if (Math.abs((gray[y * width + x] ?? 0) - bg) > delta) {
        rows[y] = (rows[y] ?? 0) + 1
        cols[x] = (cols[x] ?? 0) + 1
      }
    }
  }
  const minRow = Math.max(2, Math.round(width * 0.1))
  const minCol = Math.max(2, Math.round(height * 0.1))
  const top = rows.findIndex((n) => n >= minRow)
  const bottom = height - 1 - [...rows].reverse().findIndex((n) => n >= minRow)
  const left = cols.findIndex((n) => n >= minCol)
  const right = width - 1 - [...cols].reverse().findIndex((n) => n >= minCol)
  if (top < 0 || left < 0 || bottom < top || right < left) return null
  const box = { x: left, y: top, w: right - left + 1, h: bottom - top + 1 }
  const area = (box.w * box.h) / (width * height)
  // Almost the whole frame (nothing to cut) or a speck (not a document): keep the photo.
  if (area > 0.92 || area < 0.15) return null
  return box
}

// scaleBox maps a box found on a small analysis image back to the full image, with a margin.
export function scaleBox(
  box: Box,
  factor: number,
  width: number,
  height: number,
  margin = 0.02,
): Box {
  const mx = Math.round(width * margin)
  const my = Math.round(height * margin)
  const x = Math.max(0, Math.floor(box.x * factor) - mx)
  const y = Math.max(0, Math.floor(box.y * factor) - my)
  const r = Math.min(width, Math.ceil((box.x + box.w) * factor) + mx)
  const b = Math.min(height, Math.ceil((box.y + box.h) * factor) + my)
  return { x, y, w: r - x, h: b - y }
}

const MAX_SIDE = 2400
const PROBE = 160

// cropPhoto crops and downsizes a camera photo to JPEG; on any trouble (no canvas, a format the
// browser cannot decode) the original file is returned unchanged.
export async function cropPhoto(file: File): Promise<File> {
  try {
    if (!file.type.startsWith('image/') || typeof createImageBitmap !== 'function') return file
    const bitmap = await createImageBitmap(file)
    const { width, height } = bitmap
    const k = Math.min(1, PROBE / Math.max(width, height))
    const pw = Math.max(1, Math.round(width * k))
    const ph = Math.max(1, Math.round(height * k))
    const probe = document.createElement('canvas')
    probe.width = pw
    probe.height = ph
    const pctx = probe.getContext('2d')
    if (!pctx) return file
    pctx.drawImage(bitmap, 0, 0, pw, ph)
    const rgba = pctx.getImageData(0, 0, pw, ph).data
    const gray = new Uint8ClampedArray(pw * ph)
    for (let i = 0; i < pw * ph; i++) {
      gray[i] =
        0.299 * (rgba[i * 4] ?? 0) + 0.587 * (rgba[i * 4 + 1] ?? 0) + 0.114 * (rgba[i * 4 + 2] ?? 0)
    }
    const found = findBounds(gray, pw, ph)
    const box = found ? scaleBox(found, 1 / k, width, height) : { x: 0, y: 0, w: width, h: height }
    const s = Math.min(1, MAX_SIDE / Math.max(box.w, box.h))
    const out = document.createElement('canvas')
    out.width = Math.round(box.w * s)
    out.height = Math.round(box.h * s)
    const octx = out.getContext('2d')
    if (!octx) return file
    octx.drawImage(bitmap, box.x, box.y, box.w, box.h, 0, 0, out.width, out.height)
    bitmap.close?.()
    const blob = await new Promise<Blob | null>((resolve) =>
      out.toBlob(resolve, 'image/jpeg', 0.85),
    )
    if (!blob) return file
    const name = file.name.replace(/\.[^.]+$/, '') || 'scan'
    return new File([blob], `${name}.jpg`, { type: 'image/jpeg' })
  } catch {
    return file
  }
}
