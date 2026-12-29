import { act, render, waitFor } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { describe, expect, it } from 'vitest'
import { TAX_TAGS } from './financeApi.ts'
import { type TxParams, useTxParams } from './useTxParams.ts'

// The router commits navigations in a transition, so a handler can run before the page re-renders
// after an earlier write: these tests call two setters from the same (stale) render on purpose.
let latest: TxParams | undefined
function Probe() {
  latest = useTxParams()
  return null
}

function setup(path: string) {
  latest = undefined
  const router = createMemoryRouter([{ path: '/money', element: <Probe /> }], {
    initialEntries: [path],
  })
  render(<RouterProvider router={router} />)
  const params = () => {
    if (!latest) throw new Error('not rendered')
    return latest
  }
  return { router, params }
}

const search = (router: ReturnType<typeof setup>['router']) =>
  new URLSearchParams(router.state.location.search)

describe('useTxParams', () => {
  it('keeps a search typed just before the drawer closes', async () => {
    const { router, params } = setup('/money')
    await act(async () => params().openTx('t1'))
    await waitFor(() => expect(params().tx).toBe('t1'))

    const stale = params()
    await act(async () => {
      stale.setQ('Maler')
      // Still the render where the drawer entry was ours: going Back would drop the search.
      stale.closeTx()
    })
    await waitFor(() => expect(params().tx).toBeNull())
    expect(router.state.location.pathname).toBe('/money')
    expect(search(router).get('q')).toBe('Maler')
    expect(search(router).has('tx')).toBe(false)
  })

  it('still closes a drawer it opened by going Back', async () => {
    const { router, params } = setup('/money?q=Maler')
    await act(async () => params().openTx('t1'))
    await waitFor(() => expect(params().tx).toBe('t1'))
    await act(async () => params().closeTx())
    await waitFor(() => expect(params().tx).toBeNull())
    expect(router.state.historyAction).toBe('POP')
    expect(search(router).get('q')).toBe('Maler')
  })

  it('forgets its writes once the location moves on, also Back to the same entry', async () => {
    const { router, params } = setup('/money')
    await act(async () => params().openTx('t1'))
    await waitFor(() => expect(params().tx).toBe('t1'))
    await act(() => router.navigate(-1))
    await waitFor(() => expect(params().tx).toBeNull())
    await act(async () => params().setQ('Maler'))
    await waitFor(() => expect(params().q).toBe('Maler'))
    expect(search(router).has('tx')).toBe(false)
  })

  it('applies two writes made from one render on top of each other', async () => {
    const { router, params } = setup('/money')
    const tag = TAX_TAGS[0]
    const stale = params()
    await act(async () => {
      stale.setQ('Maler')
      stale.setFilter('tag', tag)
    })
    await waitFor(() => expect(params().tag).toBe(tag))
    expect(search(router).get('q')).toBe('Maler')
  })
})
