import { describe, expect, it } from 'vitest'
import { findBounds, scaleBox } from './edge.ts'

// A dark table (40) with a white sheet (230) from (20,10) to (69,89) in a 100×100 frame.
function photo(w = 100, h = 100, sheet = { x: 20, y: 10, w: 50, h: 80 }, bg = 40, fg = 230) {
  const g = new Uint8ClampedArray(w * h).fill(bg)
  for (let y = sheet.y; y < sheet.y + sheet.h; y++) {
    for (let x = sheet.x; x < sheet.x + sheet.w; x++) g[y * w + x] = fg
  }
  return g
}

describe('edge crop', () => {
  it('finds the sheet on the table', () => {
    expect(findBounds(photo(), 100, 100)).toEqual({ x: 20, y: 10, w: 50, h: 80 })
  })

  it('ignores a few noisy pixels', () => {
    const g = photo()
    g[5] = 255
    g[99 * 100 + 98] = 255
    expect(findBounds(g, 100, 100)).toEqual({ x: 20, y: 10, w: 50, h: 80 })
  })

  it('keeps the photo when the sheet fills the frame or nothing stands out', () => {
    expect(findBounds(photo(100, 100, { x: 1, y: 1, w: 98, h: 98 }), 100, 100)).toBeNull()
    expect(findBounds(new Uint8ClampedArray(100 * 100).fill(120), 100, 100)).toBeNull()
    expect(findBounds(photo(100, 100, { x: 50, y: 50, w: 5, h: 5 }), 100, 100)).toBeNull()
    expect(findBounds(new Uint8ClampedArray(4), 2, 2)).toBeNull()
  })

  it('maps the probe box back to the full photo with a margin, inside the frame', () => {
    expect(scaleBox({ x: 20, y: 10, w: 50, h: 80 }, 10, 1000, 1000)).toEqual({
      x: 180,
      y: 80,
      w: 540,
      h: 840,
    })
    expect(scaleBox({ x: 0, y: 0, w: 100, h: 100 }, 10, 1000, 1000)).toEqual({
      x: 0,
      y: 0,
      w: 1000,
      h: 1000,
    })
  })
})
