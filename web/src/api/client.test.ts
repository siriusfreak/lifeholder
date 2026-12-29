import { describe, expect, it, vi } from 'vitest'
import { setupMswServer } from '../test/msw.ts'
import { isProblem, reloadOncePerCooldown, toApiError, whenVisible } from './client.ts'

setupMswServer()

describe('toApiError', () => {
  it('synthesises a problem when the body is not one', () => {
    const err = toApiError('oops', new Response(null, { status: 502, statusText: 'Bad Gateway' }))
    expect(err.problem).toEqual({ type: 'about:blank', title: 'Bad Gateway', status: 502 })
  })
})

describe('isProblem', () => {
  const cases: [unknown, boolean][] = [
    [{ title: 'x', status: 400 }, true],
    [{ title: 'x' }, false],
    [null, false],
    ['x', false],
  ]
  for (const [v, want] of cases) {
    it(`${JSON.stringify(v)} -> ${want}`, () => expect(isProblem(v)).toBe(want))
  }
})

describe('reloadOncePerCooldown', () => {
  function memoryStorage() {
    const m = new Map<string, string>()
    return {
      getItem: (k: string) => m.get(k) ?? null,
      setItem: (k: string, v: string) => void m.set(k, v),
    }
  }

  it('reloads once, then not again within 30 s, then again after', () => {
    const reload = vi.fn()
    const storage = memoryStorage()
    expect(reloadOncePerCooldown(reload, storage, 1_000_000)).toBe(true)
    expect(reloadOncePerCooldown(reload, storage, 1_010_000)).toBe(false)
    expect(reloadOncePerCooldown(reload, storage, 1_031_000)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(2)
  })

  it('still reloads when storage throws', () => {
    const reload = vi.fn()
    const broken = {
      getItem: () => {
        throw new Error('blocked')
      },
      setItem: () => {},
    }
    expect(reloadOncePerCooldown(reload, broken, 5)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
  })
})

describe('whenVisible', () => {
  function fakeDoc(state: DocumentVisibilityState) {
    const listeners = new Set<() => void>()
    return {
      visibilityState: state,
      addEventListener: (_: string, l: () => void) => void listeners.add(l),
      removeEventListener: (_: string, l: () => void) => void listeners.delete(l),
      set(v: DocumentVisibilityState) {
        this.visibilityState = v
        for (const l of [...listeners]) l()
      },
      listeners,
    }
  }

  it('runs at once in a visible tab', () => {
    const fn = vi.fn()
    whenVisible(fn, fakeDoc('visible') as unknown as Document)
    expect(fn).toHaveBeenCalledTimes(1)
  })

  it('waits for a hidden tab to become visible, then runs once', () => {
    const fn = vi.fn()
    const doc = fakeDoc('hidden')
    whenVisible(fn, doc as unknown as Document)
    expect(fn).not.toHaveBeenCalled()
    doc.set('hidden')
    expect(fn).not.toHaveBeenCalled()
    doc.set('visible')
    doc.set('hidden')
    doc.set('visible')
    expect(fn).toHaveBeenCalledTimes(1)
    expect(doc.listeners.size).toBe(0)
  })
})
