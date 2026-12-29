// latestSave stores a setting the person can change again before the server has answered (the UI
// language): one request at a time, so two quick switches cannot reach the server out of order
// and leave the earlier one stored. A value asked for while a request is in flight waits for it,
// and of several waiting only the latest goes; only the answer to the last value is handed to
// `saved`, so a late answer cannot undo a newer choice. flush sends a waiting value at once, for
// a page that is going away (pagehide) and cannot wait for the request in flight.
export interface LatestSave<T> {
  save: (value: T) => void
  flush: () => void
}

export function latestSave<T, R>(
  send: (value: T) => Promise<R>,
  saved: (answer: R) => void,
): LatestSave<T> {
  let busy = false
  // Each value asked for is numbered; only the answer for the newest one reaches `saved`, whether
  // it went in turn or by flush (a flushed value no longer waits, yet the answer in flight is
  // still for an older one).
  let newest = 0
  let waiting: { value: T; seq: number } | undefined
  const answer = (seq: number) => (a: R) => {
    if (seq === newest) saved(a)
  }
  const run = (value: T, seq: number) => {
    busy = true
    send(value)
      .then(answer(seq))
      .catch(() => undefined)
      .finally(() => {
        busy = false
        const next = waiting
        waiting = undefined
        if (next) run(next.value, next.seq)
      })
  }
  return {
    save(value) {
      const seq = ++newest
      if (busy) waiting = { value, seq }
      else run(value, seq)
    },
    flush() {
      const next = waiting
      waiting = undefined
      if (next)
        send(next.value)
          .then(answer(next.seq))
          .catch(() => undefined)
    },
  }
}
