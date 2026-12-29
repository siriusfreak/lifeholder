import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { MemoryRouter, useLocation } from 'react-router'
import { describe, expect, it } from 'vitest'
import { param, readState, useUrlState, writeState } from './useUrlState.ts'

const schema = {
  q: param.string({ max: 5 }),
  view: param.oneOf(['list', 'grid'], 'list'),
  sort: param.optionalOneOf(['date', 'amount']),
  page: param.int({ fallback: 1, min: 1, max: 99 }),
  all: param.flag(),
  open: param.open(),
} as const

describe('useUrlState', () => {
  it('reads every parameter, falling back to the default on anything odd', () => {
    const s = readState(
      schema,
      new URLSearchParams('q=abcdefgh&view=tiles&sort=amount&page=0&all=1&open=task:t1'),
    )
    expect(s).toEqual({
      q: 'abcde',
      view: 'list',
      sort: 'amount',
      page: 1,
      all: true,
      open: { kind: 'task', id: 't1' },
    })
    expect(readState(schema, new URLSearchParams('page=12x&open=bad'))).toMatchObject({
      page: 1,
      open: null,
      sort: undefined,
      all: false,
    })
  })

  it('writes only what changed, drops defaults and keeps the other parameters', () => {
    const next = writeState(schema, new URLSearchParams('scope=mine&page=3&q=x'), {
      page: 1,
      view: 'grid',
      q: '',
      open: { kind: 'subscription', id: 's1' },
    })
    expect(next.toString()).toBe('scope=mine&view=grid&open=subscription%3As1')
  })

  it('is a hook over the router’s search parameters', () => {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <MemoryRouter initialEntries={['/x?scope=mine&view=grid']}>{children}</MemoryRouter>
    )
    const { result } = renderHook(() => [useUrlState(schema), useLocation()] as const, { wrapper })
    expect(result.current[0][0].view).toBe('grid')
    act(() => result.current[0][1]({ view: 'list', page: 4 }))
    expect(result.current[0][0]).toMatchObject({ view: 'list', page: 4 })
    expect(result.current[1].search).toBe('?scope=mine&page=4')
  })
})
