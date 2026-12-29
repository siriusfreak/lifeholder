import { useInfiniteQuery } from '@connectrpc/connect-query'
import { useCallback, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { shellMessages } from '../../../i18n/shell.ts'
import { Button } from '../../../ui/kit/Button.tsx'
import { KbdHints } from '../../../ui/kit/Kbd.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { canStep, stepPeriod } from '../../../ui/period.ts'
import { useListKeyboard } from '../../../ui/useListKeyboard.ts'
import { TxDrawer } from '../drawers/TxDrawer.tsx'
import { messages } from '../i18n.ts'
import { GOTO_KEYS, tabPath } from '../links.ts'
import { TxBulk } from '../parts/TxBulk.tsx'
import { TxDayTable } from '../parts/TxDayTable.tsx'
import { TxFilterBar } from '../parts/TxFilterBar.tsx'
import { TxKpis } from '../parts/TxKpis.tsx'
import { TransactionService, txListInput, useAccountMap, useCats } from '../queries.ts'
import { rowSelector } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import { useTxParams } from '../useTxParams.ts'
import s from './TransactionsView.module.css'

// Деньги → Транзакции (money/money-transactions.html, mobile/mobile-money.html) on
// lifeholder.finance.v1: the KPI strip, the filter bar, the table grouped by day with J/K/X and
// the bulk bar, and the booking's RecordDrawer. Period, filters and the open booking live in the
// URL (useTxParams), so a citation (?open=transaction:<id>) opens it and Back/Forward restore the
// view.
export function TransactionsView() {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { scope } = useScope()
  const navigate = useNavigate()
  const cats = useCats()
  const { accounts, byId } = useAccountMap(scope)
  const tp = useTxParams()
  const { filters, period, tx } = tp

  const list = useInfiniteQuery(
    TransactionService.method.listTransactions,
    txListInput(scope, filters),
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.transactions) ?? [], [list.data])
  const ids = useMemo(() => items.map((x) => x.id), [items])

  const tableRef = useRef<HTMLTableElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const [cursor, setCursor] = useState<string | null>(null)
  const [helpOpen, setHelpOpen] = useState(false)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const toggle = useCallback(
    (id: string) =>
      setSelected((prev) => {
        const next = new Set(prev)
        if (next.has(id)) next.delete(id)
        else next.add(id)
        return next
      }),
    [],
  )
  const toggleAll = useCallback(
    () =>
      setSelected((prev) =>
        ids.length > 0 && ids.every((id) => prev.has(id)) ? new Set() : new Set(ids),
      ),
    [ids],
  )
  const clear = useCallback(() => setSelected(new Set()), [])
  // Only rows still on screen count (a filter change leaves the others out of the bulk run).
  const chosen = useMemo(() => items.filter((x) => selected.has(x.id)), [items, selected])

  // The last opened row, for returning focus after the drawer closes (tx is null by then).
  const lastTx = useRef<string | null>(null)
  if (tx) lastTx.current = tx
  const rowButton = useCallback(
    (id: string | null) =>
      id ? (tableRef.current?.querySelector<HTMLElement>(rowSelector(id)) ?? null) : null,
    [],
  )

  const move = useCallback(
    (id: string, index: number) => {
      if (index === ids.length - 1 && list.hasNextPage && !list.isFetchingNextPage) {
        void list.fetchNextPage()
      }
      if (tx) tp.moveTx(id)
      else setCursor(id)
      const btn = rowButton(id)
      btn?.scrollIntoView?.({ block: 'nearest' })
      if (!tx) btn?.focus()
    },
    [ids.length, list, tx, tp, rowButton],
  )

  useListKeyboard({
    ids,
    activeId: tx ?? cursor,
    onMove: move,
    onOpen: tp.openTx,
    onToggle: toggle,
    onPrevPeriod: () => canStep(period, -1) && tp.setPeriod(stepPeriod(period, -1)),
    onNextPeriod: () => canStep(period, 1) && tp.setPeriod(stepPeriod(period, 1)),
    focusSearch: () => searchRef.current?.focus(),
    openHelp: () => setHelpOpen(true),
    goTo: Object.fromEntries(
      Object.entries(GOTO_KEYS).map(([key, tab]) => [
        key,
        () => navigate({ pathname: tabPath(tab), search: scopeSearch(scope) }),
      ]),
    ),
    arrowScope: () => [
      tableRef.current,
      document.querySelector<HTMLElement>('[data-testid="tx-detail"]'),
    ],
  })

  const withYear = filters.period.from.slice(0, 4) !== filters.period.to.slice(0, 4)
  const filtered = tp.activeCount > 0

  return (
    <>
      <TxKpis filters={filters} period={period} filtered={filtered} />
      <TxFilterBar
        tp={tp}
        cats={cats}
        accounts={accounts}
        searchRef={searchRef}
        helpOpen={helpOpen}
        onHelpOpen={setHelpOpen}
      />
      <section className={s.list} aria-label={tm('list.label')} data-testid="tx-list">
        {list.isPending ? (
          <Skeleton rows={6} label={tm('list.loading')} />
        ) : list.isError ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : items.length === 0 ? (
          <EmptyList filtered={filtered} onReset={tp.reset} />
        ) : (
          <>
            <TxDayTable
              items={items}
              cats={cats}
              accounts={byId}
              openId={tx}
              cursorId={tx ?? cursor}
              selected={selected}
              withYear={withYear}
              hasMore={list.hasNextPage}
              onOpen={tp.openTx}
              onCursor={setCursor}
              onToggle={toggle}
              onToggleAll={toggleAll}
              tableRef={tableRef}
            />
            <div className={s.foot}>
              {list.hasNextPage && (
                <Button
                  size="sm"
                  isDisabled={list.isFetchingNextPage}
                  data-testid="tx-more"
                  onPress={() => void list.fetchNextPage()}
                >
                  {tm('list.more')}
                </Button>
              )}
              <span className={s.shown} data-testid="tx-shown">
                {t(list.hasNextPage ? 'foot.shownMore' : 'foot.shown', { n: items.length })}
              </span>
              <span className={s.hints}>
                <KbdHints
                  items={[
                    { keys: ['J', 'K'], text: t('hint.move') },
                    { keys: 'X', text: t('hint.select') },
                    { keys: '↵', text: t('hint.open') },
                    { keys: '/', text: t('hint.search') },
                  ]}
                />
              </span>
            </div>
            {chosen.length > 0 && <TxBulk selected={chosen} cats={cats} onClear={clear} />}
          </>
        )}
      </section>
      <TxDrawer
        txId={tx}
        ids={ids}
        items={items}
        hasMore={list.hasNextPage}
        listPending={list.isPending}
        cats={cats}
        accounts={byId}
        period={period}
        onPeriod={tp.setPeriod}
        onMove={tp.moveTx}
        onClose={tp.closeTx}
        returnFocusTo={() => rowButton(lastTx.current)}
      />
    </>
  )
}

function EmptyList({ filtered, onReset }: { filtered: boolean; onReset: () => void }) {
  const tm = useT(messages)
  const ts = useT(shellMessages)
  const { scope } = useScope()
  const search = scopeSearch(scope)
  if (filtered) {
    return (
      <div className={s.empty} data-testid="tx-empty">
        <p>{tm('list.emptyFiltered')}</p>
        <Button size="sm" onPress={onReset}>
          {ts('ui.filter.reset')}
        </Button>
      </div>
    )
  }
  return (
    <div className={s.empty} data-testid="tx-empty">
      <p>
        {tm('list.empty')} {tm('list.emptyActions')}
      </p>
      <div className={s.emptyActions}>
        <Link className="btn" to={{ pathname: '/system/settings', search, hash: 'connections' }}>
          {tm('add.connect')}
        </Link>
        <Link className="btn" to={{ pathname: '/money/accounts', search, hash: 'import' }}>
          {tm('add.import')}
        </Link>
      </div>
    </div>
  )
}
