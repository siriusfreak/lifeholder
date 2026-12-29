import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Finding,
  FindingSeverity,
  type Hausrat,
  type Item,
  type ListInventoryItemsResponse,
  SuggestionField,
} from '../../gen/lifeholder/inventory/v1/inventory_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { HausratForm, ImportForm, ItemForm } from './forms.tsx'
import { ItemDrawer } from './ItemDrawer.tsx'
import { messages } from './i18n.ts'
import s from './inventory.module.css'
import {
  categoryName,
  claimPackUrl,
  findingName,
  InventoryService,
  isProblem,
  todayISO,
  useInvalidateInventory,
  warrantyEnd,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

// The thing open in the drawer (?item=<id>), the add form and the gone ones shown.
const schema = {
  item: param.string({ max: 64 }),
  add: param.flag(),
  gone: param.flag(),
}

type Apply = { field: SuggestionField; value: string; documentId: string }

// «Страхование» (PLAN §2.2 Страхование/Hausrat, §2.3 template 5) on lifeholder.inventory.v1: the
// Hausrat check on top (a Versicherungssumme below the things means Unterversicherung, a policy's
// sum to take over), the things and their Neuwert against the sum, the things by room with a
// drawer each, and the claim pack for the insurer beside them. Adding, the Hausrat facts and the
// import from purchases are FormDrawers.
export function InventoryPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const items = useQuery(InventoryService.method.listInventoryItems, { disposed: p.gone })
  const hausrat = useQuery(InventoryService.method.getInventoryHausrat, {})
  const [importing, setImporting] = useState(false)
  const [setup, setSetup] = useState<{ apply?: Apply } | null>(null)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const h = hausrat.data?.hausrat
  const list = items.data
  return (
    <div className={s.page} data-testid="inventory-page">
      <ObligationsHeader>
        <Button data-testid="inv-import-open" onPress={() => setImporting(true)}>
          <Icon name="box" size={16} />
          {t('action.import')}
        </Button>
        <Button variant="pri" data-testid="inv-add" onPress={() => set({ add: true })}>
          <Icon name="plus" size={16} />
          {t('action.add')}
        </Button>
      </ObligationsHeader>
      {items.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : items.isError ? (
        <ErrorState error={items.error} onRetry={() => void items.refetch()} />
      ) : (
        <RecordTracker
          testId="inv-tracker"
          actions={
            <Actions
              t={t}
              h={h}
              items={list?.items ?? []}
              onSetup={(apply) => setSetup(apply ? { apply } : {})}
              onOpen={(id) => set({ item: id })}
            />
          }
          kpis={<Kpis t={t} list={list} h={h} />}
          list={
            <Items
              t={t}
              list={list}
              gone={p.gone}
              onGone={(gone) => set({ gone })}
              openId={p.item || null}
              onOpen={(id) => set({ item: id ?? '' })}
              selected={selected}
              setSelected={setSelected}
            />
          }
          aside={
            <div className={s.col}>
              {h ? (
                <HausratCard t={t} h={h} onSetup={() => setSetup({})} />
              ) : hausrat.isError ? (
                <ErrorState error={hausrat.error} onRetry={() => void hausrat.refetch()} />
              ) : null}
              <ClaimCard
                t={t}
                count={list?.count ?? 0}
                rooms={list?.rooms ?? []}
                selected={selected}
                clear={() => setSelected(new Set())}
              />
            </div>
          }
        />
      )}
      <ItemDrawer
        id={p.item || null}
        items={list?.items ?? []}
        rooms={list?.rooms ?? []}
        onMove={(id) => set({ item: id })}
        onClose={() => set({ item: '' })}
      />
      <ItemForm
        open={p.add}
        rooms={list?.rooms ?? []}
        onClose={() => set({ add: false })}
        onCreated={(id) => set({ add: false, item: id })}
      />
      <ImportForm open={importing} onClose={() => setImporting(false)} />
      {h && (
        <HausratForm
          open={setup !== null}
          h={h}
          apply={setup?.apply}
          onClose={() => setSetup(null)}
        />
      )}
    </div>
  )
}

// «Требует действия»: what the Hausrat check finds (Unterversicherung, a missing sum or area, the
// Wertsachen over their limit), a sum or an area a policy names, and things returned to the shop.
function Actions({
  t,
  h,
  items,
  onSetup,
  onOpen,
}: {
  t: T
  h: Hausrat | undefined
  items: readonly Item[]
  onSetup: (apply?: Apply) => void
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  const out: ActionItem[] = []
  for (const f of h?.findings ?? []) {
    if (!isProblem(f)) continue
    out.push({
      id: `finding-${findingName(f.code)}`,
      urgent: f.severity === FindingSeverity.CRITICAL,
      chip: {
        label: t(f.severity === FindingSeverity.CRITICAL ? 'act.under' : 'act.check'),
        tone: f.severity === FindingSeverity.CRITICAL ? 'danger' : 'warn',
      },
      text: <FindingText t={t} f={f} />,
      action: { label: t('act.setup'), onPress: () => onSetup() },
    })
  }
  for (const sg of h?.suggestions ?? []) {
    const sum = sg.field === SuggestionField.INSURED_SUM
    out.push({
      id: `suggestion-${sg.field}-${sg.documentId}`,
      chip: { label: t('act.policy'), tone: 'agent' },
      text: t('hausrat.from', {
        source: sg.source,
        value: sum ? fmt.money(sg.value) : `${fmt.number(Number(sg.value), 1)} m²`,
      }),
      action: {
        label: t('hausrat.apply'),
        onPress: () => onSetup({ field: sg.field, value: sg.value, documentId: sg.documentId }),
      },
    })
  }
  for (const it of items) {
    if (!it.orderReturned || it.disposedOn) continue
    out.push({
      id: `returned-${it.id}`,
      chip: { label: t('item.returned'), tone: 'warn' },
      text: `${it.name} — ${t('item.returnedHint')}`,
      action: { label: t('act.open'), onPress: () => onOpen(it.id) },
    })
  }
  return <ActionStrip items={out} testId="inv-actions" />
}

function FindingText({ t, f }: { t: T; f: Finding }) {
  const { fmt } = useLocale()
  return (
    <>
      {t(`finding.${findingName(f.code)}`, {
        amount: f.amount ? fmt.money(f.amount.amount) : '',
        limit: f.limit ? fmt.money(f.limit.amount) : '',
      })}
    </>
  )
}

function Kpis({
  t,
  list,
  h,
}: {
  t: T
  list: ListInventoryItemsResponse | undefined
  h: Hausrat | undefined
}) {
  const { fmt } = useLocale()
  const pct = h?.ratio ? Math.round(Number(h.ratio) * 100) : null
  const items: Kpi[] = [
    {
      id: 'count',
      label: t('kpi.items'),
      value: <span data-testid="inv-kpi-count">{list?.count ?? 0}</span>,
      ...(list?.unvalued ? { sub: t('kpi.unvalued', { n: list.unvalued }) } : {}),
    },
    {
      id: 'total',
      label: t('kpi.total'),
      value: (
        <span data-testid="inv-kpi-total">
          <Amount
            value={h?.total?.amount ?? list?.total?.amount ?? '0'}
            currency="EUR"
            tone="none"
          />
        </span>
      ),
      ...(h
        ? { sub: t('kpi.counted', { amount: fmt.money(h.householdTotal?.amount ?? '0') }) }
        : {}),
    },
    {
      id: 'sum',
      label: t('kpi.sum'),
      value: (
        <span data-testid="inv-kpi-sum">
          {h?.insuredSum ? (
            <Amount value={h.insuredSum.amount} currency="EUR" tone="none" />
          ) : (
            t('kpi.noSum')
          )}
        </span>
      ),
      ...(pct !== null && pct < 100
        ? { sub: t('kpi.ratio', { pct }), tone: 'danger' as const }
        : h?.recommendedSum
          ? { sub: t('hausrat.recommended', { amount: fmt.money(h.recommendedSum.amount) }) }
          : {}),
    },
    {
      id: 'valuables',
      label: t('kpi.valuables'),
      value: <Amount value={list?.valuablesTotal?.amount ?? '0'} currency="EUR" tone="none" />,
      ...(h?.valuablesCapPct
        ? { sub: t('kpi.cap', { pct: fmt.number(Number(h.valuablesCapPct), 0) }) }
        : {}),
    },
  ]
  return (
    <div data-testid="inv-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

// The things by room: name, category, warranty and value; a search, the gone ones on request and
// a selection for the claim pack.
function Items({
  t,
  list,
  gone,
  onGone,
  openId,
  onOpen,
  selected,
  setSelected,
}: {
  t: T
  list: ListInventoryItemsResponse | undefined
  gone: boolean
  onGone: (v: boolean) => void
  openId: string | null
  onOpen: (id: string | null) => void
  selected: ReadonlySet<string>
  setSelected: (s: ReadonlySet<string>) => void
}) {
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [q, setQ] = useState('')
  const today = todayISO()
  const items = list?.items ?? []
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase()
    if (!needle) return items
    return items.filter((it) =>
      [it.name, it.brand, it.model, it.serialNo, it.merchant, it.room]
        .join(' ')
        .toLowerCase()
        .includes(needle),
    )
  }, [items, q])
  const rooms = [...new Set(shown.map((it) => it.room))].sort((a, b) =>
    a === '' ? 1 : b === '' ? -1 : a.localeCompare(b),
  )
  const groups = rooms.map((r) => {
    const rows = shown.filter((it) => it.room === r)
    return {
      id: r || 'none',
      label: r || t('items.room.none'),
      meta: fmt.money(rows.reduce((sum, it) => sum + Number(it.total?.amount ?? 0), 0)),
      rows,
    }
  })
  const toggle = (id: string) => {
    const n = new Set(selected)
    if (n.has(id)) n.delete(id)
    else n.add(id)
    setSelected(n)
  }
  const status =
    items.length === 0 ? (
      <p className={s.empty} data-testid="inv-empty">
        {t('items.empty')}
      </p>
    ) : shown.length === 0 ? (
      <p className={s.empty}>{t('items.none')}</p>
    ) : undefined
  return (
    <RecordList<Item>
      label={t('items.title')}
      testId="inv-items"
      rowTestId="inv-row"
      rows={shown}
      groups={groups}
      rowKey={(it) => it.id}
      rowName={(it) => it.name}
      titleLabel={t('col.name')}
      title={(it) => (
        <>
          {it.name}
          {it.quantity > 1 && <span className={s.muted}> {t('item.qty', { n: it.quantity })}</span>}
        </>
      )}
      sub={(it) =>
        [
          [it.brand, it.model].filter(Boolean).join(' '),
          it.serialNo ? `SN ${it.serialNo}` : '',
          !it.mine
            ? t('item.partner')
            : it.visibility === Visibility.PRIVATE
              ? t('item.private')
              : '',
          it.disposedOn ? t('item.gone', { date: fmt.date(it.disposedOn) }) : '',
        ]
          .filter(Boolean)
          .join(' · ')
      }
      lead={() => <Icon name="sofa" size={16} />}
      columns={[
        {
          id: 'category',
          label: t('form.category'),
          width: 'md',
          priority: 'low',
          render: (it) => (
            <span className={s.chips}>
              <span>{t(`cat.${categoryName(it.category)}`)}</span>
              {it.valuable && <Chip tone="warn">{t('item.valuable')}</Chip>}
            </span>
          ),
        },
        {
          id: 'warranty',
          label: t('col.warranty'),
          width: 'md',
          priority: 'low',
          render: (it) => {
            const end = warrantyEnd(it)
            if (!end) return <span className={s.muted}>—</span>
            return end >= today ? (
              <Chip tone="ok">{t('item.warrantyUntil', { date: fmt.date(end) })}</Chip>
            ) : (
              <span className={s.muted}>{t('item.warrantyOver')}</span>
            )
          },
        },
        {
          id: 'value',
          label: t('col.value'),
          width: 'md',
          align: 'end',
          render: (it) =>
            it.purchasePrice || it.replacementValue ? (
              <span data-testid="inv-row-value">
                <Amount value={it.total?.amount ?? '0'} currency="EUR" tone="none" />
              </span>
            ) : (
              <span className={s.muted}>{t('item.noValue')}</span>
            ),
        },
      ]}
      openId={openId}
      onOpen={onOpen}
      selected={selected}
      onToggle={toggle}
      onToggleAll={() =>
        setSelected(
          shown.every((it) => selected.has(it.id)) ? new Set() : new Set(shown.map((it) => it.id)),
        )
      }
      tone={(it) => (it.disposedOn ? 'dim' : it.orderReturned ? 'attn' : undefined)}
      toolbar={
        <div className={s.toolbar}>
          <TextField
            aria-label={t('items.search')}
            placeholder={t('items.search')}
            value={q}
            onChange={setQ}
            start={<Icon name="search" size={16} />}
            data-testid="inv-search"
          />
          <Switch isSelected={gone} onChange={onGone}>
            {t('items.showGone')}
          </Switch>
        </div>
      }
      density={{ value: density, onChange: setDensity }}
      {...(status ? { status } : {})}
      foot={t('items.foot', { n: items.length })}
    />
  )
}

// The check in words: what counts, the rule of 650 €/m², what the insurer would pay at the ratio,
// and whether the person's private things count (as a sum only).
function HausratCard({ t, h, onSetup }: { t: T; h: Hausrat; onSetup: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateInventory()
  const share = useMutation(InventoryService.method.setInventoryPrivateShare, {
    onSettled: () => invalidate(),
  })
  const pct = h.ratio ? Math.round(Number(h.ratio) * 100) : null
  return (
    <div data-testid="inv-hausrat">
      <Card
        title={t('hausrat.title')}
        actions={
          <Button size="sm" onPress={onSetup} data-testid="inv-hausrat-setup">
            {t('act.setup')}
          </Button>
        }
      >
        <div className={s.col}>
          <ul className={s.plain}>
            {h.findings.map((f) => (
              <li
                key={f.code}
                className={s.finding}
                data-severity={findingSeverity(f.severity)}
                data-testid={`inv-finding-${findingName(f.code)}`}
              >
                <FindingText t={t} f={f} />
              </li>
            ))}
          </ul>
          <p className={s.muted}>
            {t('hausrat.counted', {
              household: fmt.money(h.householdTotal?.amount ?? '0'),
              shared:
                h.sharedPrivateMembers > 0
                  ? t('hausrat.sharedPart', {
                      n: h.sharedPrivateMembers,
                      amount: fmt.money(h.sharedPrivateTotal?.amount ?? '0'),
                    })
                  : '',
            })}
          </p>
          {h.recommendedSum && (
            <p className={s.muted}>
              {t('hausrat.recommended', { amount: fmt.money(h.recommendedSum.amount) })}
            </p>
          )}
          {h.suggestedSum && (
            <p className={s.line} data-testid="inv-suggested">
              {t('hausrat.suggested', { amount: fmt.money(h.suggestedSum.amount) })}
            </p>
          )}
          {pct !== null && pct < 100 && (
            <p className={s.warn}>
              {t('hausrat.ratio', { pct })}{' '}
              {t('hausrat.example', { amount: fmt.money((Number(h.ratio) * 10000).toFixed(0)) })}
            </p>
          )}
          {(h.ownPrivateCount > 0 || h.ownSharePrivate) && (
            <div className={s.col}>
              <Switch
                isSelected={h.ownSharePrivate}
                isDisabled={share.isPending}
                onChange={(on) => share.mutate({ share: on })}
                data-testid="inv-share"
              >
                {t('hausrat.share', { amount: fmt.money(h.ownPrivateTotal?.amount ?? '0') })}
              </Switch>
              <p className={s.muted}>
                {h.ownSharePrivate
                  ? t('hausrat.shared')
                  : t('hausrat.ownPrivate', {
                      n: h.ownPrivateCount,
                      amount: fmt.money(h.ownPrivateTotal?.amount ?? '0'),
                    })}{' '}
                {t('hausrat.shareHint')}
              </p>
            </div>
          )}
          {share.error && (
            <div className="notice error" role="alert">
              {t('failed', { reason: errorText(share.error) })}
            </div>
          )}
        </div>
      </Card>
    </div>
  )
}

function findingSeverity(sv: FindingSeverity): 'ok' | 'info' | 'warn' | 'crit' {
  switch (sv) {
    case FindingSeverity.CRITICAL:
      return 'crit'
    case FindingSeverity.WARNING:
      return 'warn'
    case FindingSeverity.OK:
      return 'ok'
    default:
      return 'info'
  }
}

// «Пакет для страховой»: the Schadenaufstellung of the selected things (else all, or a room) to
// print or as a ZIP with the receipts.
function ClaimCard({
  t,
  count,
  rooms,
  selected,
  clear,
}: {
  t: T
  count: number
  rooms: readonly string[]
  selected: ReadonlySet<string>
  clear: () => void
}) {
  const [room, setRoom] = useState('')
  const ids = [...selected]
  return (
    <div data-testid="inv-claim">
      <Card title={t('claim.title')}>
        <div className={s.col}>
          <p className={s.muted}>{t('claim.lead')}</p>
          {count === 0 ? (
            <p className={s.muted} data-testid="inv-claim-empty">
              {t('claim.empty')}
            </p>
          ) : (
            <>
              <p className={s.line} data-testid="inv-claim-count">
                {ids.length > 0
                  ? t('claim.selected', { n: ids.length })
                  : t('claim.all', { n: count })}
                {ids.length > 0 && (
                  <Button size="sm" variant="ghost" onPress={clear}>
                    {t('claim.clear')}
                  </Button>
                )}
              </p>
              {ids.length === 0 && rooms.length > 0 && (
                <Select<string>
                  label={t('claim.room')}
                  value={room || '*'}
                  onChange={(v) => setRoom(v === '*' || v === null ? '' : v)}
                  options={[
                    { id: '*', label: t('claim.allRooms') },
                    ...rooms.map((r) => ({ id: r, label: r })),
                  ]}
                />
              )}
              <div className={s.actions}>
                <a
                  className="btn"
                  href={claimPackUrl('html', ids, ids.length ? '' : room)}
                  target="_blank"
                  rel="noopener"
                  data-testid="inv-claim-html"
                >
                  {t('claim.print')}
                </a>
                <a
                  className="btn pri"
                  href={claimPackUrl('zip', ids, ids.length ? '' : room)}
                  download
                  data-testid="inv-claim-zip"
                >
                  {t('claim.zip')}
                </a>
              </div>
              <p className={s.muted}>{t('claim.printHint')}</p>
            </>
          )}
        </div>
      </Card>
    </div>
  )
}
