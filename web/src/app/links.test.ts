import { describe, expect, it } from 'vitest'
import { RecordKind } from '../gen/lifeholder/common/v1/ref_pb.ts'
import { modules } from '../modules/registry.ts'
import { buildHubs, locate } from './hubs.ts'
import { links, parseOpen, RECORD_KINDS, RECORD_PAGES, translateOpen } from './links.ts'

describe('links', () => {
  it('has a page for every RecordKind of the proto, and only those', () => {
    const proto = Object.keys(RecordKind)
      .filter((k) => Number.isNaN(Number(k)) && k !== 'UNSPECIFIED' && k !== 'EXTENSION')
      .map((k) => k.toLowerCase())
      .sort()
    expect([...RECORD_KINDS].sort()).toEqual(proto)
  })

  it('opens every record kind on a page of its hub', () => {
    const hubs = buildHubs(modules)
    for (const kind of RECORD_KINDS) {
      const page = RECORD_PAGES[kind]
      expect(locate(hubs, page.path), `${kind} → ${page.path}`).toBeDefined()
      const legacy = page.legacy?.('x1')
      if (legacy?.pathname) expect(locate(hubs, legacy.pathname), kind).toBeDefined()
    }
  })

  it('builds hub and record links, the scope kept', () => {
    expect(links.hub('home')).toBe('/')
    expect(links.hub('money')).toBe('/money')
    expect(links.hub('money', { tab: 'analysis/fees', scope: 'mine' })).toBe(
      '/money/analysis/fees?scope=mine',
    )
    expect(links.hub('system', { tab: '/settings' })).toBe('/system/settings')
    expect(links.hub('plan', { scope: 'all' })).toBe('/plan')
    expect(links.record('transaction', 't1')).toBe('/money?open=transaction%3At1')
    expect(links.record('tax_item', 'i1', { scope: 'household' })).toBe(
      '/papers/tax?scope=household&open=tax_item%3Ai1',
    )
    // A document has a page of its own.
    expect(links.record('document', 'd1')).toBe('/papers/documents/d1')
    expect(links.record('document', 'd1', { params: { page: '2' } })).toBe(
      '/papers/documents/d1?page=2',
    )
    expect(links.document('d 1', { page: 3, q: 'REWE' })).toBe(
      '/papers/documents/d%201?page=3&q=REWE',
    )
    expect(links.document('d1', { page: 1 })).toBe('/papers/documents/d1')
    expect(links.shareLinks()).toBe('/papers/documents/links')
    expect(locate(buildHubs(modules), links.shareLinks())?.tab?.key).toBe('documents:documents')
  })

  it('reads ?open= strictly', () => {
    expect(parseOpen('task:abc-1')).toEqual({ kind: 'task', id: 'abc-1' })
    expect(parseOpen('nope:1')).toBeNull()
    expect(parseOpen('task:')).toBeNull()
    expect(parseOpen(':1')).toBeNull()
    expect(parseOpen('task:a/b')).toBeNull()
    expect(parseOpen(`task:${'x'.repeat(65)}`)).toBeNull()
    expect(parseOpen(null)).toBeNull()
  })

  it('translates ?open= for the pages that still read their own parameter', () => {
    // Money reads ?open= itself.
    expect(translateOpen('?open=transaction:t1&scope=mine')).toBeNull()
    // «Дела и сроки» reads ?open= itself, for a task and for a case.
    expect(translateOpen('?open=task:t1&scope=mine')).toBeNull()
    expect(translateOpen('?open=case:c1')).toBeNull()
    expect(translateOpen('?open=broker_account:a1&scope=mine')).toBe(
      '/plan/invest?scope=mine&account=a1',
    )
    expect(translateOpen('?open=document:d1')).toBe('/papers/documents/d1')
    // «Почта» reads ?open= itself.
    expect(translateOpen('?open=email:e1')).toBeNull()
    expect(translateOpen('?open=mail_extraction:x1')).toBeNull()
    // A page that reads ?open= itself (none yet), or something that is not a reference: untouched.
    expect(translateOpen('?open=fee_hint:h1')).toBeNull()
    expect(translateOpen('?open=doc:42')).toBeNull()
    expect(translateOpen('?scope=mine')).toBeNull()
  })
})
