import { describe, expect, it, vi } from 'vitest'
import { latestSave } from './latestSave.ts'

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const tick = () => new Promise((r) => setTimeout(r, 0))

describe('latestSave', () => {
  it('sends one value at a time, the latest of those that waited, and keeps only its answer', async () => {
    const calls: { value: string; d: ReturnType<typeof deferred<string>> }[] = []
    const send = vi.fn((value: string) => {
      const d = deferred<string>()
      calls.push({ value, d })
      return d.promise
    })
    const saved = vi.fn()
    const s = latestSave(send, saved)
    s.save('en')
    s.save('ru')
    s.save('de')
    // The second switch waits for the first: nothing can overtake it on the way.
    expect(calls.map((c) => c.value)).toEqual(['en'])
    calls[0]?.d.resolve('answer en')
    await tick()
    // «ru» was replaced by «de» while it waited; the answer to «en» is stale.
    expect(calls.map((c) => c.value)).toEqual(['en', 'de'])
    expect(saved).not.toHaveBeenCalled()
    calls[1]?.d.resolve('answer de')
    await tick()
    expect(saved).toHaveBeenCalledExactlyOnceWith('answer de')
    // Idle again: the next value goes at once.
    s.save('ru')
    expect(calls.map((c) => c.value)).toEqual(['en', 'de', 'ru'])
  })

  it('goes on after a failed request', async () => {
    const answers = [deferred<string>(), deferred<string>()]
    const send = vi.fn(
      (_: string) => answers[send.mock.calls.length - 1]?.promise ?? Promise.reject(),
    )
    const saved = vi.fn()
    const s = latestSave(send, saved)
    s.save('en')
    s.save('ru')
    answers[0]?.reject(new Error('offline'))
    await tick()
    expect(send).toHaveBeenLastCalledWith('ru')
    answers[1]?.resolve('answer ru')
    await tick()
    expect(saved).toHaveBeenCalledExactlyOnceWith('answer ru')
  })

  it('sends a waiting value at once when the page goes away', () => {
    const send = vi.fn((_: string) => new Promise<string>(() => undefined))
    const s = latestSave(send, vi.fn())
    s.flush()
    expect(send).not.toHaveBeenCalled()
    s.save('en')
    s.save('ru')
    s.flush()
    expect(send.mock.calls.map(([v]) => v)).toEqual(['en', 'ru'])
    s.flush()
    expect(send).toHaveBeenCalledTimes(2)
  })

  it('keeps the flushed value’s answer, not the older one still in flight', async () => {
    const calls: { value: string; d: ReturnType<typeof deferred<string>> }[] = []
    const send = vi.fn((value: string) => {
      const d = deferred<string>()
      calls.push({ value, d })
      return d.promise
    })
    const saved = vi.fn()
    const s = latestSave(send, saved)
    s.save('en')
    s.save('ru')
    // pagehide: «ru» goes at once while «en» is still on its way.
    s.flush()
    expect(calls.map((c) => c.value)).toEqual(['en', 'ru'])
    calls[1]?.d.resolve('answer ru')
    await tick()
    calls[0]?.d.resolve('answer en')
    await tick()
    // The late «en» answer must not overwrite the chosen «ru» (a page back from the bfcache).
    expect(saved).toHaveBeenCalledExactlyOnceWith('answer ru')
  })
})
