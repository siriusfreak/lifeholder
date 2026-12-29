import { describe, expect, it } from 'vitest'
import {
  MessageRole,
  MessageStatus,
  ProposalCardStatus,
} from '../../gen/lifeholder/agent/v1/chat_pb.ts'
import { toFrame } from './queries.ts'
import { parseEventBlock, readEventStream, type StreamEvent } from './sse.ts'

function streamOf(chunks: string[]): ReadableStream<Uint8Array> {
  const enc = new TextEncoder()
  return new ReadableStream({
    start(c) {
      for (const ch of chunks) c.enqueue(enc.encode(ch))
      c.close()
    },
  })
}

describe('readEventStream', () => {
  it('reassembles events split across chunks, joins data lines and skips comments', async () => {
    const got: StreamEvent[] = []
    await readEventStream(
      streamOf([
        'event: delta\nda',
        'ta: {"text":"a"}\n\n: ping\n\n',
        'event: delta\r\ndata: {"text":"line1\\nline2"}\r\n\r\n',
        'event: done\ndata: {"x":1,\ndata: "y":2}\n\n',
        'event: delta\ndata: {"text":"tail"}',
      ]),
      (e) => got.push(e),
    )
    expect(got).toEqual([
      { event: 'delta', data: '{"text":"a"}' },
      { event: 'delta', data: '{"text":"line1\\nline2"}' },
      { event: 'done', data: '{"x":1,\n"y":2}' },
      { event: 'delta', data: '{"text":"tail"}' },
    ])
  })

  it('finds an event boundary whose CRLF is split across chunks', async () => {
    const got: StreamEvent[] = []
    await readEventStream(
      streamOf([
        'event: delta\r\ndata: {"text":"a"}\r\n\r',
        '\nevent: delta\r\ndata: {"text":"b"}\r\n\r\n',
      ]),
      (e) => got.push(e),
    )
    expect(got).toEqual([
      { event: 'delta', data: '{"text":"a"}' },
      { event: 'delta', data: '{"text":"b"}' },
    ])
  })

  it('splits a multi-byte character across chunks correctly', async () => {
    const bytes = new TextEncoder().encode('event: delta\ndata: {"text":"ё€"}\n\n')
    const got: StreamEvent[] = []
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(bytes.slice(0, 27))
        c.enqueue(bytes.slice(27))
        c.close()
      },
    })
    await readEventStream(body, (e) => got.push(e))
    expect(JSON.parse(got[0]?.data ?? '{}').text).toBe('ё€')
  })
})

describe('parseEventBlock / toFrame', () => {
  it('defaults the event name and ignores frames without data', () => {
    expect(parseEventBlock('data: x')).toEqual({ event: 'message', data: 'x' })
    expect(parseEventBlock(': ping')).toBeNull()
  })

  it('maps server events to frames and drops unknown or broken ones', () => {
    expect(toFrame('delta', '{"text":"hi"}')).toEqual({ type: 'delta', text: 'hi' })
    expect(toFrame('tool_call', '{"id":"c1","name":"search_records","ok":false}')).toMatchObject({
      type: 'tool_call',
      tool: { id: 'c1', name: 'search_records', ok: false },
    })
    // A message frame is the REST JSON of the stored message, read into the proto type.
    const done = toFrame(
      'done',
      '{"id":"m2","seq":2,"role":"assistant","content":"ok","tool_calls":[],"refs":[],"proposals":[{"id":"p1","status":"proposed","params":{"query":"q"}}],"status":"stopped","error_code":"stopped","created_at":"2026-11-20T10:00:00Z"}',
    )
    expect(done).toMatchObject({
      type: 'done',
      message: {
        id: 'm2',
        role: MessageRole.ASSISTANT,
        status: MessageStatus.STOPPED,
        errorCode: 'stopped',
        proposals: [{ id: 'p1', status: ProposalCardStatus.PROPOSED, params: { query: 'q' } }],
      },
    })
    expect(toFrame('reset', '{}')).toBeNull()
    expect(toFrame('delta', 'not json')).toBeNull()
  })
})
