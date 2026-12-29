// Reads a text/event-stream response body (the streaming chat turn, api/agent.yaml). EventSource
// cannot POST, so the turn is a fetch whose body is parsed here: events are separated by a blank
// line, `event:` names them, `data:` lines are joined with newlines, comments (`: ping`) are skipped.

export interface StreamEvent {
  event: string
  data: string
}

export function parseEventBlock(block: string): StreamEvent | null {
  let event = 'message'
  const data: string[] = []
  for (const raw of block.split('\n')) {
    const line = raw.endsWith('\r') ? raw.slice(0, -1) : raw
    if (line === '' || line.startsWith(':')) continue
    const colon = line.indexOf(':')
    const field = colon < 0 ? line : line.slice(0, colon)
    let value = colon < 0 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'event') event = value
    else if (field === 'data') data.push(value)
  }
  if (data.length === 0) return null
  return { event, data: data.join('\n') }
}

// Calls onEvent for every complete event until the stream ends. Aborting signal cancels the read
// (fetch aborts the body too, but not every fetch implementation ties the two together).
export async function readEventStream(
  body: ReadableStream<Uint8Array>,
  onEvent: (e: StreamEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const reader = body.getReader()
  const cancel = () => void reader.cancel().catch(() => undefined)
  if (signal?.aborted) cancel()
  signal?.addEventListener('abort', cancel, { once: true })
  const decoder = new TextDecoder()
  let buffer = ''
  try {
    for (;;) {
      const { done, value } = await reader.read()
      // Normalised on the whole buffer: a CRLF split across two chunks still becomes one LF.
      buffer = (buffer + decoder.decode(value, { stream: !done })).replace(/\r\n/g, '\n')
      let cut = buffer.indexOf('\n\n')
      while (cut >= 0) {
        const ev = parseEventBlock(buffer.slice(0, cut))
        buffer = buffer.slice(cut + 2)
        if (ev) onEvent(ev)
        cut = buffer.indexOf('\n\n')
      }
      if (done) break
    }
    const tail = parseEventBlock(buffer)
    if (tail) onEvent(tail)
  } finally {
    signal?.removeEventListener('abort', cancel)
    reader.releaseLock()
  }
}
