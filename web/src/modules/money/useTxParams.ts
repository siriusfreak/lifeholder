import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { formatOpen, OPEN_PARAM, parseOpen } from '../../app/links.ts'
import {
  type PeriodValue,
  parsePeriod,
  parsePeriodStrict,
  periodParam,
  periodRange,
} from '../../ui/period.ts'
import { TAX_TAGS, type TaxTag, type TxFilters } from './financeApi.ts'

// The booking open in the drawer is ?open=transaction:<id> (app/links.ts, owner decision
// fe-links_contract); ?tx=<id> is the old form, still in mail, notifications and server-built
// links, and is rewritten to it.
export const TX_PARAM = 'tx'
const TX_KIND = 'transaction'
// Ids are UUIDs; the check only keeps characters an id can have (a selector or path stays safe).
const ID = /^[0-9A-Za-z-]{1,64}$/
const FILTER_PARAMS = ['account', 'category', 'tag', 'q'] as const
export type FilterParam = 'account' | 'category' | 'tag'

interface TxState {
  // The drawer entry was pushed by us, so closing it can go back instead of adding history.
  txPushed?: boolean
}

function isTag(v: string | null): v is TaxTag {
  return v !== null && (TAX_TAGS as readonly string[]).includes(v)
}

// The open booking of ?open=, null when nothing (or something else) is open.
export function openTxId(params: URLSearchParams): string | null {
  const ref = parseOpen(params.get(OPEN_PARAM))
  return ref?.kind === TX_KIND && ID.test(ref.id) ? ref.id : null
}

export function openTxValue(id: string): string {
  return formatOpen({ kind: TX_KIND, id })
}

// The canonical form of the Money list params, or null when they already are canonical: a legacy
// ?month= becomes ?period=, a legacy ?tx= becomes ?open=transaction:, bad values are dropped, the
// current month is written as nothing.
export function normaliseTxParams(
  params: URLSearchParams,
  now = new Date(),
): URLSearchParams | null {
  const p = new URLSearchParams(params)
  const legacy = p.get('month')
  if (legacy !== null) {
    p.delete('month')
    if (!p.has('period')) p.set('period', legacy)
  }
  const raw = p.get('period')
  if (raw !== null) {
    const v = parsePeriodStrict(raw, now)
    const canonical = v ? periodParam(v, now) : null
    if (canonical === null) p.delete('period')
    else p.set('period', canonical)
  }
  const tag = p.get('tag')
  if (tag !== null && !isTag(tag)) p.delete('tag')
  for (const name of ['account', 'category', 'q']) {
    if (p.get(name) === '') p.delete(name)
  }
  // Ids end up in selectors and API paths: anything else is a broken link.
  const account = p.get('account')
  if (account !== null && !ID.test(account)) p.delete('account')
  const legacyTx = p.get(TX_PARAM)
  if (legacyTx !== null) {
    p.delete(TX_PARAM)
    if (ID.test(legacyTx) && !p.has(OPEN_PARAM)) p.set(OPEN_PARAM, openTxValue(legacyTx))
  }
  const open = p.get(OPEN_PARAM)
  if (open?.startsWith(`${TX_KIND}:`) && openTxId(p) === null) p.delete(OPEN_PARAM)
  const q = p.get('q')
  if (q !== null && q.length > 100) p.set('q', q.slice(0, 100))
  return p.toString() === params.toString() ? null : p
}

// Filters, period and the open transaction of the Money list, all kept in the URL: Back/Forward
// restore them, a link can carry them. Filters push history entries; typing in search and moving
// between rows replace the current one.
export function useTxParams() {
  const [params, setParams] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()
  const state = (location.state ?? null) as TxState | null
  // The router commits a navigation in a transition, so params and location.state of this render
  // can lag behind a write made a moment ago (a search typed, then the drawer closed before the
  // page re-rendered). What we last wrote on top of this location wins until the location moves:
  // otherwise closing would go Back past the new search, or rebuild the URL without it. Read at
  // call time, never during render: a handler of the previous render must see it.
  const written = useRef<{ key: string; search: string; state: TxState | null } | null>(null)
  const pendingWrite = useCallback(
    () => (written.current?.key === location.key ? written.current : null),
    [location.key],
  )
  // Once a location renders, its writes are history: an entry we wrote on top of and then came
  // Back to has the same key, and must not bring back what we wrote then.
  useEffect(() => {
    if (written.current?.key !== location.key) written.current = null
  }, [location.key])

  useEffect(() => {
    const fixed = normaliseTxParams(params)
    if (fixed) setParams(fixed, { replace: true, state: location.state })
  }, [params, setParams, location.state])

  const periodRaw = params.get('period') ?? params.get('month')
  const period = useMemo(() => parsePeriod(periodRaw), [periodRaw])
  const accountRaw = params.get('account')
  const account = accountRaw && ID.test(accountRaw) ? accountRaw : undefined
  const category = params.get('category') || undefined
  const tagRaw = params.get('tag')
  const tag = isTag(tagRaw) ? tagRaw : undefined
  const q = params.get('q') || undefined
  // Until the effect above rewrites it, an old ?tx= opens the drawer as well.
  const legacyTx = params.get(TX_PARAM)
  const tx = openTxId(params) ?? (legacyTx && ID.test(legacyTx) ? legacyTx : null)

  const filters = useMemo<TxFilters>(
    () => ({ period: periodRange(period), accountId: account, category, taxTag: tag, q }),
    [period, account, category, tag, q],
  )

  const update = useCallback(
    (fn: (p: URLSearchParams) => void, opts: { replace?: boolean; state?: unknown } = {}) => {
      const p = new URLSearchParams(pendingWrite()?.search ?? params)
      p.delete('month')
      fn(p)
      const next = (opts.state ?? null) as TxState | null
      written.current = { key: location.key, search: p.toString(), state: next }
      setParams(p, { replace: opts.replace ?? false, state: next })
    },
    [setParams, params, location.key, pendingWrite],
  )

  const setPeriod = useCallback(
    (v: PeriodValue) =>
      update((p) => {
        const raw = periodParam(v)
        if (raw === null) p.delete('period')
        else p.set('period', raw)
      }),
    [update],
  )

  const setFilter = useCallback(
    (name: FilterParam, value: string | undefined) =>
      update((p) => {
        if (value) p.set(name, value)
        else p.delete(name)
      }),
    [update],
  )

  // Replaces the entry, and forgets that the drawer entry was ours: closing must then delete ?open=
  // in place instead of going Back to the entry before the drawer (which has the old search).
  const setQ = useCallback(
    (value: string) =>
      update(
        (p) => {
          if (value) p.set('q', value.slice(0, 100))
          else p.delete('q')
        },
        { replace: true },
      ),
    [update],
  )

  // The account, category and tag at once («Фильтры · n ×»), the search and order kept.
  const clearFilters = useCallback(
    () =>
      update((p) => {
        for (const name of ['account', 'category', 'tag'] satisfies FilterParam[]) p.delete(name)
      }),
    [update],
  )

  const reset = useCallback(
    () =>
      update((p) => {
        for (const name of FILTER_PARAMS) p.delete(name)
        p.delete('dir')
      }),
    [update],
  )

  // Opening pushes an entry (Back closes the drawer); switching rows while it is open replaces.
  const liveState = useCallback(() => {
    const w = pendingWrite()
    return w ? w.state : state
  }, [pendingWrite, state])

  const openTx = useCallback(
    (id: string) => {
      const open = openTxId(new URLSearchParams(pendingWrite()?.search ?? params))
      if (open)
        update((p) => p.set(OPEN_PARAM, openTxValue(id)), { replace: true, state: liveState() })
      else
        update((p) => p.set(OPEN_PARAM, openTxValue(id)), {
          state: { txPushed: true } satisfies TxState,
        })
    },
    [update, params, pendingWrite, liveState],
  )

  const moveTx = useCallback(
    (id: string) =>
      update((p) => p.set(OPEN_PARAM, openTxValue(id)), { replace: true, state: liveState() }),
    [update, liveState],
  )

  const closeTx = useCallback(() => {
    if (liveState()?.txPushed) navigate(-1)
    else
      update(
        (p) => {
          p.delete(OPEN_PARAM)
          p.delete(TX_PARAM)
        },
        { replace: true },
      )
  }, [liveState, navigate, update])

  const activeCount = [account, category, tag, q].filter(Boolean).length

  return {
    period,
    filters,
    account,
    category,
    tag,
    q,
    tx,
    activeCount,
    setPeriod,
    setFilter,
    clearFilters,
    setQ,
    reset,
    openTx,
    moveTx,
    closeTx,
  }
}

export type TxParams = ReturnType<typeof useTxParams>
