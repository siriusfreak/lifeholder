import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { useDensity } from '../../../app/density.tsx'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { param, useUrlState } from '../../../app/useUrlState.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { KbdHints } from '../../../ui/kit/Kbd.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { useListKeyboard } from '../../../ui/useListKeyboard.ts'
import { CategoryReviewTab } from '../CategoryReviewTab.tsx'
import { TxDrawer } from '../drawers/TxDrawer.tsx'
import { GOTO_KEYS, tabPath } from '../links.ts'
import { useAccountMap, useCats } from '../queries.ts'
import { txMessages } from '../txMessages.ts'
import { useTxParams } from '../useTxParams.ts'
import { AllStories } from './AllStories.tsx'
import { queueMessages } from './messages.ts'
import { Accounts, Links, Plans, Receipts, Rules, Stories } from './QueueItems.tsx'
import s from './ReviewQueue.module.css'
import { Uncategorized, useDecide } from './Uncategorized.tsx'
import { KINDS, type Kind, useReviewQueue } from './useQueue.ts'

const schema = {
  kind: param.oneOf(KINDS, 'all'),
  // With kind=stories: every story, or only open or closed ones (the old «Истории» tab).
  stories: param.oneOf(['none', 'all', 'open', 'closed'] as const, 'none'),
}

// Деньги → «На проверке» (money/money-review.html, owner decision: one queue): the agent's money
// plans on top, then the bookings without a category by day, then receipts, transfers and
// duplicates, stories waiting for money, accounts and debits, suggested rules. The chips narrow it
// to one kind (?kind=, so a link can point at «Чеки»); J/K move through the bookings, X selects,
// ⌘↵ accepts the suggestions of the selection (or of the row under the cursor), ⌫ skips it, ↵
// opens the booking's drawer. Each row is a card on a phone with 44 px decision buttons.
export function ReviewQueue() {
  const t = useT(queueMessages)
  const tt = useT(txMessages)
  const errorText = useDescribeError()
  const navigate = useNavigate()
  const { scope } = useScope()
  const { density, setDensity } = useDensity()
  const [url, setUrl] = useUrlState(schema)
  const cats = useCats()
  const { byId } = useAccountMap(scope)
  const names = useMemo(() => new Map([...byId].map(([id, a]) => [id, a.name])), [byId])
  const q = useReviewQueue(scope, names)
  const tp = useTxParams()
  const decide = useDecide(cats)

  // Skipped rows leave the view until the queue reloads (nothing is stored).
  const [skipped, setSkipped] = useState<ReadonlySet<string>>(new Set())
  const rows = useMemo(
    () => q.uncategorized.filter((x) => !skipped.has(x.id)),
    [q.uncategorized, skipped],
  )
  const ids = useMemo(() => rows.map((x) => x.id), [rows])
  const [cursor, setCursor] = useState<string | null>(null)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  useEffect(() => {
    // A decided row leaves the selection with the list.
    setSelected((sel) => {
      const next = new Set([...sel].filter((id) => ids.includes(id)))
      return next.size === sel.size ? sel : next
    })
  }, [ids])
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
  const clear = useCallback(() => setSelected(new Set()), [])
  const skip = useCallback(
    (list: readonly string[]) => setSkipped((prev) => new Set([...prev, ...list])),
    [],
  )

  const listRef = useRef<HTMLDivElement>(null)
  const rowButton = useCallback(
    (id: string | null) =>
      id
        ? (listRef.current?.querySelector<HTMLElement>(`[data-tx-row="${CSS.escape(id)}"]`) ?? null)
        : null,
    [],
  )
  const lastTx = useRef<string | null>(null)
  if (tp.tx) lastTx.current = tp.tx
  const showRows = url.kind === 'all' || url.kind === 'uncategorized'

  useListKeyboard({
    ids: showRows ? ids : [],
    activeId: tp.tx ?? cursor,
    onMove: (id, index) => {
      if (index === ids.length - 1 && q.more.has && !q.more.loading) q.more.load()
      if (tp.tx) tp.moveTx(id)
      else setCursor(id)
      const btn = rowButton(id)
      btn?.scrollIntoView?.({ block: 'nearest' })
      if (!tp.tx) btn?.focus()
    },
    onOpen: tp.openTx,
    onToggle: toggle,
    goTo: Object.fromEntries(
      Object.entries(GOTO_KEYS).map(([key, tab]) => [
        key,
        () => navigate({ pathname: tabPath(tab), search: scopeSearch(scope) }),
      ]),
    ),
    arrowScope: () => [listRef.current],
    enabled: tp.tx === null,
  })

  // ⌘↵ accepts, ⌫ skips: the selection, or the row under the cursor; Esc drops the selection.
  // Only while the rows are on screen and the key is meant for the queue: not in a field, an
  // open dialog, a menu or another panel (the docked assistant).
  const pageRef = useRef<HTMLDivElement>(null)
  const keyRef = useRef({ rows, selected, cursor, showRows, decide })
  keyRef.current = { rows, selected, cursor, showRows, decide }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || tp.tx) return
      const { rows: list, selected: sel, cursor: cur, showRows: on, decide: d } = keyRef.current
      if (!on) return
      const target = e.target instanceof HTMLElement ? e.target : null
      if (target?.isContentEditable) return
      if (target?.closest('input, textarea, select, [role="dialog"], [role="menu"]')) return
      if (document.querySelector('[aria-modal="true"]')) return
      if (target && target !== document.body && !pageRef.current?.contains(target)) return
      if (e.key === 'Escape' && sel.size > 0) {
        e.preventDefault()
        clear()
        return
      }
      const chosen =
        sel.size > 0 ? list.filter((x) => sel.has(x.id)) : list.filter((x) => x.id === cur)
      if (chosen.length === 0) return
      if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
        e.preventDefault()
        void d.accept(chosen).then(clear)
      } else if (e.key === 'Backspace' && !e.metaKey && !e.ctrlKey && !e.altKey) {
        e.preventDefault()
        skip(chosen.map((x) => x.id))
        clear()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [clear, skip, tp.tx])

  // A decided or skipped row leaves the list: the cursor moves to the row that took its place,
  // and focus with it when it was on the row that went (else it would fall to the page).
  const prevIds = useRef(ids)
  useEffect(() => {
    const before = prevIds.current
    prevIds.current = ids
    if (cursor === null || ids.includes(cursor)) return
    const at = before.indexOf(cursor)
    const next = before.slice(at + 1).find((id) => ids.includes(id)) ?? ids[ids.length - 1] ?? null
    setCursor(next)
    const lost = document.activeElement === null || document.activeElement === document.body
    if (next && lost) rowButton(next)?.focus()
  }, [ids, cursor, rowButton])

  const show = (k: Kind) => url.kind === 'all' || url.kind === k
  // Only the skipped rows still waiting count off: one categorised elsewhere since is already
  // out of the server's total.
  const skippedHere = q.uncategorized.filter((x) => skipped.has(x.id)).length
  const counts = { ...q.counts, uncategorized: Math.max(0, q.counts.uncategorized - skippedHere) }
  const total = Object.entries(counts)
    .filter(([k]) => k !== 'all')
    .reduce((n, [, v]) => n + v, 0)
  const allStories = url.kind === 'stories' && url.stories !== 'none'
  const empty =
    url.kind === 'groups' || allStories
      ? false
      : url.kind === 'all'
        ? total === 0
        : counts[url.kind] === 0

  return (
    <div className={s.page} data-density={density} ref={pageRef}>
      <p className={s.lead}>{t('page.sub')}</p>
      <div className={s.toolbar}>
        {/* biome-ignore lint/a11y/useSemanticElements: a group of toggle buttons, not a form fieldset */}
        <div className={s.kinds} role="group" aria-label={t('kind.label')}>
          {KINDS.filter(
            (k) => k === 'all' || k === 'groups' || k === url.kind || counts[k] > 0,
          ).map((k) => (
            <button
              key={k}
              type="button"
              className={s.kind}
              aria-pressed={url.kind === k}
              data-testid={`queue-kind-${k}`}
              onClick={() => setUrl({ kind: k, stories: 'none' }, { replace: true })}
            >
              {t(`kind.${k}`)}
              {k !== 'groups' && (
                <span className={s.kindCount}>{k === 'all' ? total : counts[k]}</span>
              )}
            </button>
          ))}
        </div>
        <span className={s.density}>
          <SegmentedControl
            label={tt('density.label')}
            size="sm"
            options={[
              { value: 'comfortable', label: tt('density.comfortable') },
              { value: 'compact', label: tt('density.compact') },
            ]}
            value={density}
            onChange={setDensity}
          />
        </span>
      </div>
      {q.error !== null && !q.pending && (
        <div className="notice error" role="alert">
          {t('error.part', { reason: errorText(q.error) })}
        </div>
      )}
      {q.pending ? (
        <Skeleton rows={6} label={t('page.label')} />
      ) : empty ? (
        q.error !== null && url.kind === 'all' ? (
          <ErrorState error={q.error} onRetry={q.refetch} />
        ) : (
          <div className={s.empty} data-testid="queue-empty">
            <h2 className={s.emptyTitle}>{t('empty.title')}</h2>
            <p>{url.kind === 'all' ? t('empty.text') : t('empty.kind')}</p>
            <Link className="btn" to={{ pathname: '/money', search: scopeSearch(scope) }}>
              {t('empty.toTransactions')}
            </Link>
          </div>
        )
      ) : (
        <div className={s.sections} data-testid="queue-sections">
          {show('plans') && q.plans.length > 0 && <Plans plans={q.plans} />}
          {showRows && rows.length > 0 && (
            <Uncategorized
              items={rows}
              total={counts.uncategorized}
              cats={cats}
              cursorId={tp.tx ?? cursor}
              selected={selected}
              onToggle={toggle}
              onOpen={tp.openTx}
              onCursor={setCursor}
              onSkip={skip}
              onClear={clear}
              more={q.more}
              decide={decide}
              listRef={listRef}
            />
          )}
          {show('receipts') && q.receipts.length > 0 && <Receipts items={q.receipts} />}
          {show('links') && q.links.length > 0 && <Links items={q.links} onOpen={tp.openTx} />}
          {allStories ? (
            <AllStories
              filter={url.stories === 'none' ? 'all' : url.stories}
              onFilter={(f) => setUrl({ kind: 'stories', stories: f ?? 'none' }, { replace: true })}
              onOpen={tp.openTx}
            />
          ) : (
            show('stories') &&
            q.stories.length > 0 && (
              <Stories
                items={q.stories}
                onOpen={tp.openTx}
                onAll={() => setUrl({ kind: 'stories', stories: 'all' })}
              />
            )
          )}
          {show('accounts') && (q.accounts.length > 0 || q.debits.length > 0) && (
            <Accounts accounts={q.accounts} debits={q.debits} onOpen={tp.openTx} />
          )}
          {show('rules') && q.rules.length > 0 && <Rules items={q.rules} cats={cats} />}
          {url.kind === 'groups' && <CategoryReviewTab />}
          {showRows && rows.length > 0 && (
            <p className={s.keys}>
              <KbdHints
                items={[
                  { keys: ['J', 'K'], text: t('hint.move') },
                  { keys: 'X', text: t('hint.select') },
                  { keys: '⌘↵', text: t('hint.accept') },
                  { keys: '↵', text: t('hint.open') },
                  { keys: '⌫', text: t('hint.skip') },
                ]}
              />
            </p>
          )}
        </div>
      )}
      <TxDrawer
        txId={tp.tx}
        ids={ids}
        items={rows}
        hasMore={q.more.has}
        listPending={q.pending}
        cats={cats}
        accounts={byId}
        onMove={tp.moveTx}
        onClose={tp.closeTx}
        returnFocusTo={() => rowButton(lastTx.current)}
      />
    </div>
  )
}
