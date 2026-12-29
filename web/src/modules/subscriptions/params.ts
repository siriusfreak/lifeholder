import { useEffect } from 'react'
import { useSearchParams } from 'react-router'
import { formatOpen, OPEN_PARAM } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'

// The URL of «Подписки» and «Договоры» (app/useUrlState.ts): the record open in the drawer
// (?open=subscription:<id>, app/links.ts), the list's tab and filters, and the add form
// (?add=1, from a mail signal ?signal=<id>). The old ?sub=<id> of mail, notifications and the
// server's links becomes ?open=.

export const SUB_KIND = 'subscription'
export const SHOWS = ['active', 'new', 'ended'] as const
export type Show = (typeof SHOWS)[number]
export const WHO = ['all', 'mine', 'spouse', 'shared'] as const
export type Who = (typeof WHO)[number]

const ID = /^[0-9A-Za-z-]{1,64}$/

export const subSchema = {
  open: param.open(),
  show: param.oneOf(SHOWS, 'active'),
  who: param.oneOf(WHO, 'all'),
  category: param.string({ max: 20 }),
  q: param.string({ max: 100 }),
  add: param.flag(),
  signal: param.string({ max: 64 }),
}

export function useSubParams() {
  const [s, set] = useUrlState(subSchema)
  const [params, setParams] = useSearchParams()
  const legacy = params.get('sub')
  // ?sub=<id> → ?open=subscription:<id>, in place (no extra history entry).
  useEffect(() => {
    if (legacy === null) return
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        p.delete('sub')
        if (ID.test(legacy) && !p.has(OPEN_PARAM))
          p.set(OPEN_PARAM, formatOpen({ kind: SUB_KIND, id: legacy }))
        return p
      },
      { replace: true },
    )
  }, [legacy, setParams])
  const openId = s.open?.kind === SUB_KIND ? s.open.id : null
  return {
    ...s,
    openId,
    filtered: s.q !== '' || s.who !== 'all' || s.category !== '',
    open: (id: string | null) => set({ open: id ? { kind: SUB_KIND, id } : null }),
    setShow: (show: Show) => set({ show }),
    setWho: (who: Who) => set({ who }),
    setCategory: (category: string) => set({ category }),
    setQ: (q: string) => set({ q: q.trim() }, { replace: true }),
    setAdding: (on: boolean, signal = '') => set({ add: on, signal: on ? signal : '' }),
    // A record just added: the add form closes and its drawer opens in one URL update, so the
    // second write cannot bring ?add=1 back from the URL the first one replaced.
    created: (id: string) => set({ add: false, signal: '', open: { kind: SUB_KIND, id } }),
    reset: () => set({ q: '', who: 'all', category: '' }),
  }
}

export type SubParams = ReturnType<typeof useSubParams>
