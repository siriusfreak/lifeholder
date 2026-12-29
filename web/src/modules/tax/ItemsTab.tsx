import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { HistoryList } from '../../components/history/index.ts'
import {
  amountOf,
  DateCtl,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  CreateTaxItemRequestSchema,
  ItemStatus,
  type TaxItem,
  type TaxOverview,
  UpdateTaxItemRequestSchema,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { localizeDecimal } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { type RecordGroup, RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { type Catalogue, FLAG, hasFlag, pickable, useCatalogue } from './catalogue.tsx'
import { messages } from './i18n.ts'
import { EvidenceChips, whoLabel } from './parts.tsx'
import { taxPath } from './paths.ts'
import { amt, num, TaxService, useInvalidateTax } from './rpc.ts'
import type { T } from './shared.tsx'
import css from './tax.module.css'

const FILTERS = ['all', 'suggested', 'confirmed', 'rejected'] as const
type Filter = (typeof FILTERS)[number]

const STATUS: Record<Exclude<Filter, 'all'>, ItemStatus> = {
  suggested: ItemStatus.SUGGESTED,
  confirmed: ItemStatus.CONFIRMED,
  rejected: ItemStatus.REJECTED,
}

const STATUS_NAME: Record<number, Exclude<Filter, 'all'>> = {
  [ItemStatus.SUGGESTED]: 'suggested',
  [ItemStatus.CONFIRMED]: 'confirmed',
  [ItemStatus.REJECTED]: 'rejected',
}

const STATUS_TONE: Record<number, ChipTone> = {
  [ItemStatus.SUGGESTED]: 'agent',
  [ItemStatus.CONFIRMED]: 'ok',
  [ItemStatus.REJECTED]: 'neutral',
}

// The item open in the drawer (?open=tax_item:<id>), the status filter (?status=), the forms
// (?add=1, ?edit=<id>).
const schema = {
  open: param.open(),
  status: param.oneOf(FILTERS, 'all'),
  add: param.flag(),
  edit: param.string({ max: 64 }),
}

// «Декларация → позиции» on the record tracker: the year's items in groups by status, each in a
// drawer with its evidence and history; the suggested ones take a yes or a no in the row. «＋
// Позиция» and «Изменить» are FormDrawers.
export function ItemsTab({ t, ov }: { t: T; ov: TaxOverview }) {
  const cat = useCatalogue()
  const { density, setDensity } = useDensity()
  const errorText = useDescribeError(messages)
  const [p, set] = useUrlState(schema)
  const year = ov.year?.year ?? 0
  const invalidate = useInvalidateTax()
  const q = useQuery(TaxService.method.listTaxItems, { year })
  const decide = useMutation(TaxService.method.updateTaxItem, { onSettled: () => invalidate() })
  const all = q.data?.items ?? []
  const filter = p.status
  const rows = filter === 'all' ? all : all.filter((i) => i.status === STATUS[filter])
  const groups = useMemo<RecordGroup<TaxItem>[]>(
    () =>
      (['suggested', 'confirmed', 'rejected'] as const)
        .map((g) => {
          const list = rows.filter((i) => i.status === STATUS[g])
          const sum = list.reduce((a, i) => a + num(i.deductible), 0).toFixed(2)
          return {
            id: g,
            label: t(`filter.${g}`),
            meta: <Amount value={sum} tone="muted" />,
            rows: list,
          }
        })
        .filter((g) => g.rows.length > 0),
    [rows, t],
  )
  const ids = groups.flatMap((g) => g.rows.map((i) => i.id))
  const openId = p.open?.kind === 'tax_item' ? p.open.id : null
  const opened = openId ? all.find((i) => i.id === openId) : undefined
  const at = openId ? ids.indexOf(openId) : -1
  const openItem = (id: string) => set({ open: { kind: 'tax_item', id } })
  const editing = p.edit ? all.find((i) => i.id === p.edit) : undefined
  const counts = ov.items
  const status = q.isPending ? (
    <Skeleton rows={6} label={t('load.loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={css.empty} data-testid="tax-items-empty">
      {t('items.empty')}
    </p>
  ) : undefined

  return (
    <>
      <RecordTracker
        testId="tax-items"
        kpis={
          counts && (
            <KpiStrip
              label={t('items.title')}
              items={[
                {
                  id: 'total',
                  label: t('items.kpi.total'),
                  value: String(counts.total - counts.rejected),
                },
                {
                  id: 'confirmed',
                  label: t('items.kpi.confirmed'),
                  value: String(counts.confirmed),
                },
                {
                  id: 'suggested',
                  label: t('items.kpi.suggested'),
                  value: String(counts.suggested),
                  ...(counts.suggested > 0 ? { tone: 'warn' as const } : {}),
                },
                {
                  id: 'missing',
                  label: t('items.kpi.missing'),
                  value: String(counts.withoutEvidence),
                  ...(counts.withoutEvidence > 0 ? { tone: 'danger' as const } : {}),
                },
              ]}
            />
          )
        }
        list={
          <RecordList<TaxItem>
            label={t('items.title')}
            testId="tax-items-list"
            rowTestId="tax-item-row"
            rows={rows}
            groups={groups}
            rowKey={(i) => i.id}
            rowName={(i) => i.description || cat.category(i.category)}
            titleLabel={t('col.item')}
            title={(i) => i.description || cat.category(i.category)}
            sub={(i) => itemSub(t, cat, i)}
            lead={() => <Icon name="receipt" size={16} />}
            columns={[
              {
                id: 'who',
                label: t('col.who'),
                width: 'sm',
                priority: 'low',
                render: (i) => whoLabel(t, i.personUserId, ov.persons),
              },
              {
                id: 'evidence',
                label: t('col.evidence'),
                width: 'md',
                priority: 'low',
                render: (i) =>
                  i.evidence.length === 0 ? (
                    <Chip tone="danger">{t('evidence.none')}</Chip>
                  ) : (
                    <span className={css.muted}>
                      {t('items.evidenceN', { n: i.evidence.length })}
                    </span>
                  ),
              },
              {
                id: 'status',
                label: t('col.status'),
                width: 'md',
                render: (i) => (
                  <Chip tone={STATUS_TONE[i.status] ?? 'neutral'}>
                    {t(`status.${STATUS_NAME[i.status] ?? 'suggested'}`)}
                  </Chip>
                ),
              },
              {
                id: 'amount',
                label: t('col.deductible'),
                align: 'end',
                width: 'md',
                render: (i) => <Amount value={amt(i.deductible)} />,
              },
            ]}
            openId={openId}
            onOpen={openItem}
            decisions={(i) =>
              // A household item of the spouse is decided by either of them (the server allows it,
              // as the old page did); only its owner edits it.
              i.status === ItemStatus.SUGGESTED
                ? [
                    {
                      label: t('review.confirm'),
                      primary: true,
                      isDisabled: decide.isPending,
                      testId: 'tax-item-confirm',
                      onPress: () => decide.mutate({ id: i.id, status: ItemStatus.CONFIRMED }),
                    },
                    {
                      label: t('review.reject'),
                      isDisabled: decide.isPending,
                      testId: 'tax-item-reject',
                      onPress: () => decide.mutate({ id: i.id, status: ItemStatus.REJECTED }),
                    },
                  ]
                : undefined
            }
            tone={(i) =>
              i.status === ItemStatus.SUGGESTED
                ? 'agent'
                : i.status === ItemStatus.REJECTED
                  ? 'dim'
                  : i.evidence.length === 0
                    ? 'attn'
                    : undefined
            }
            toolbar={
              <div className={css.toolbar}>
                <div className={css.segScroll}>
                  <SegmentedControl<Filter>
                    label={t('items.filter')}
                    value={p.status}
                    onChange={(status) => set({ status })}
                    options={FILTERS.map((f) => ({
                      value: f,
                      label: t(`filter.${f}`),
                      ...(f === 'suggested' && counts ? { count: counts.suggested } : {}),
                    }))}
                  />
                </div>
                <span className={css.grow} />
                <Button variant="pri" data-testid="tax-item-add" onPress={() => set({ add: true })}>
                  <Icon name="plus" size={16} />
                  {t('items.add')}
                </Button>
              </div>
            }
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={t('items.foot', { n: rows.length })}
          />
        }
      />
      {decide.isError && (
        <p className={css.error} role="alert">
          {t('findings.failed', { reason: errorText(decide.error) })}
        </p>
      )}
      {openId && (
        <ItemDrawer
          t={t}
          it={opened}
          loading={q.isPending}
          ov={ov}
          nav={{
            onPrev: at > 0 ? () => openItem(ids[at - 1] ?? '') : undefined,
            onNext: at >= 0 && at < ids.length - 1 ? () => openItem(ids[at + 1] ?? '') : undefined,
            ...(at >= 0 ? { index: at, total: ids.length } : {}),
          }}
          busy={decide.isPending}
          onDecide={(status) => opened && decide.mutate({ id: opened.id, status })}
          onEdit={() => opened && set({ edit: opened.id, open: null })}
          onClose={() => set({ open: null })}
        />
      )}
      <NewItemForm t={t} ov={ov} open={p.add} onClose={() => set({ add: false })} />
      <EditItemForm
        t={t}
        it={editing}
        open={editing !== undefined}
        // Back to the item's drawer, where the edit started.
        onClose={() => set({ edit: '', open: p.edit ? { kind: 'tax_item', id: p.edit } : null })}
      />
    </>
  )
}

function itemSub(t: T, cat: Catalogue, i: TaxItem): string {
  const share = Number(i.deductibleShare)
  const parts = [cat.category(i.category)]
  if (i.kz) parts.push(t('item.kz', { kz: i.kz }))
  if (share > 0 && share < 1) parts.push(t('review.share', { pct: Math.round(share * 100) }))
  parts.push(i.origin === 'manual' ? t('origin.manual') : i.origin.replace('rule:', ''))
  return parts.join(' · ')
}

type DrawerTab = 'details' | 'evidence' | 'history'

function ItemDrawer({
  t,
  it,
  loading,
  ov,
  nav,
  busy,
  onDecide,
  onEdit,
  onClose,
}: {
  t: T
  it: TaxItem | undefined
  loading: boolean
  ov: TaxOverview
  nav: RecordNav
  busy: boolean
  onDecide: (s: ItemStatus) => void
  onEdit: () => void
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('details')
  const year = ov.year?.year ?? 0
  const common = {
    open: true,
    onClose,
    kind: t('items.kind'),
    icon: 'receipt' as const,
    nav,
    testId: 'tax-item-drawer',
    closeTestId: 'tax-item-drawer-close',
  }
  if (!it) {
    return (
      <RecordDrawer
        {...common}
        status={
          loading ? (
            <Skeleton rows={4} label={t('load.loading')} />
          ) : (
            <p className={css.muted}>{t('items.gone')}</p>
          )
        }
      />
    )
  }
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'details',
      label: t('items.tab.details'),
      render: () => (
        <dl className={css.kvDrawer}>
          <div>
            <dt>{t('add.category')}</dt>
            <dd>{cat.category(it.category)}</dd>
          </div>
          <div>
            <dt>{t('items.form')}</dt>
            <dd>
              {cat.form(it.form)}
              {it.kz ? ` · ${t('item.kz', { kz: it.kz })}` : ''}
            </dd>
          </div>
          <div>
            <dt>{t('col.who')}</dt>
            <dd>{whoLabel(t, it.personUserId, ov.persons)}</dd>
          </div>
          <div>
            <dt>{t('col.amount')}</dt>
            <dd>
              <Amount value={amt(it.amount)} />
            </dd>
          </div>
          {Number(it.deductibleShare) !== 1 && (
            <div>
              <dt>{t('items.share')}</dt>
              <dd>{fmt.number(Number(it.deductibleShare) * 100)} %</dd>
            </div>
          )}
          {num(it.labourAmount) > 0 && (
            <div>
              <dt>{t('add.labour')}</dt>
              <dd>
                <Amount value={amt(it.labourAmount)} />
              </dd>
            </div>
          )}
          <div>
            <dt>{t('col.deductible')}</dt>
            <dd>
              <Amount value={amt(it.deductible)} />
            </dd>
          </div>
          {it.paidOn && (
            <div>
              <dt>{t('add.paidOn')}</dt>
              <dd>{fmt.date(it.paidOn)}</dd>
            </div>
          )}
          <div>
            <dt>{t('items.origin')}</dt>
            <dd>
              {it.origin === 'manual' ? t('origin.manual') : it.origin.replace('rule:', '')}
              {it.createdAt ? ` · ${fmt.date(timestampDate(it.createdAt))}` : ''}
            </dd>
          </div>
          {it.purchaseLineId && (
            <div>
              <dt>{t('items.source')}</dt>
              <dd>
                <Link
                  to={taxPath(year, 'expenses', 'purchases', {
                    open: `tax_purchase_line:${it.purchaseLineId}`,
                  })}
                  data-testid="tax-item-purchase"
                >
                  {t('item.openPurchase')}
                </Link>
              </dd>
            </div>
          )}
          {it.insuranceId && (
            <div>
              <dt>{t('items.source')}</dt>
              <dd>
                <Link
                  to={taxPath(year, 'expenses', 'insurances', {
                    open: `tax_insurance:${it.insuranceId}`,
                  })}
                  data-testid="tax-item-insurance"
                >
                  {t('item.openInsurance')}
                </Link>
              </dd>
            </div>
          )}
        </dl>
      ),
    },
    {
      id: 'evidence',
      label: t('col.evidence'),
      count: it.evidence.length,
      attn: it.evidence.length === 0,
      render: () => (
        <div className={css.drawerPad}>
          <EvidenceChips t={t} evidence={it.evidence} year={year} detailed />
        </div>
      ),
    },
    {
      id: 'history',
      label: t('items.tab.history'),
      render: () => <HistoryList table="tax_items" id={it.id} />,
    },
  ]
  const mine = it.isMine
  return (
    <RecordDrawer<DrawerTab>
      {...common}
      title={it.description || cat.category(it.category)}
      amount={<Amount value={amt(it.deductible)} size="xl" />}
      meta={
        <>
          <Chip tone={STATUS_TONE[it.status] ?? 'neutral'}>
            {t(`status.${STATUS_NAME[it.status] ?? 'suggested'}`)}
          </Chip>
          {it.visibility === Visibility.PRIVATE && (
            <Chip tone="private">{t('findings.private')}</Chip>
          )}
        </>
      }
      byline={cat.category(it.category)}
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      {...(mine ? {} : { notice: <p className={css.muted}>{t('items.fromSpouse')}</p> })}
      footer={
        <div className={css.drawerFoot}>
          {it.status !== ItemStatus.CONFIRMED && (
            <Button
              variant="pri"
              isDisabled={busy}
              data-testid="tax-drawer-confirm"
              onPress={() => onDecide(ItemStatus.CONFIRMED)}
            >
              {t('items.confirm')}
            </Button>
          )}
          {it.status !== ItemStatus.REJECTED && (
            <Button
              isDisabled={busy}
              data-testid="tax-drawer-reject"
              onPress={() => onDecide(ItemStatus.REJECTED)}
            >
              {t('items.reject')}
            </Button>
          )}
          {it.status !== ItemStatus.SUGGESTED && (
            <Button
              variant="ghost"
              isDisabled={busy}
              data-testid="tax-drawer-reopen"
              onPress={() => onDecide(ItemStatus.SUGGESTED)}
            >
              {t('items.reopen')}
            </Button>
          )}
          <span className={css.grow} />
          {mine && (
            <Button variant="ghost" data-testid="tax-drawer-edit" onPress={onEdit}>
              {t('items.edit')}
            </Button>
          )}
        </div>
      }
    />
  )
}

// ---- the forms ----

const HOUSEHOLD = 'household'

interface NewValues {
  category: string
  personUserId: string
  description: string
  amount: string
  labourAmount: string
  paidOn: string
  visibility: 'household' | 'private'
}

function NewItemForm({
  t,
  ov,
  open,
  onClose,
}: {
  t: T
  ov: TaxOverview
  open: boolean
  onClose: () => void
}) {
  const cat = useCatalogue()
  const invalidate = useInvalidateTax()
  const create = useMutation(TaxService.method.createTaxItem)
  const me = ov.persons.find((p) => p.isMe)
  const year = ov.year?.year ?? 0
  const f = useObligationForm({
    open,
    initial: (): NewValues => ({
      // The first category a person may pick (DE: Arbeitsmittel).
      category: pickable(cat.data?.categories ?? [])[0]?.key ?? '',
      personUserId: me?.userId ?? HOUSEHOLD,
      description: '',
      amount: '',
      labourAmount: '',
      paidOn: '',
      visibility: 'household',
    }),
    schema: CreateTaxItemRequestSchema,
    toRequest: (v: NewValues): MessageInitShape<typeof CreateTaxItemRequestSchema> => {
      const owner =
        v.personUserId !== HOUSEHOLD
          ? v.personUserId
          : hasFlag(cat.entry(cat.data?.categories, v.category), FLAG.perPerson)
            ? me?.userId
            : undefined
      const labour = hasFlag(cat.entry(cat.data?.categories, v.category), FLAG.qualifyingPart)
        ? optionalAmount(v.labourAmount)
        : undefined
      const paid = optionalDate(v.paidOn)
      return {
        year,
        category: v.category,
        description: v.description.trim(),
        amount: amountOf(v.amount),
        visibility: v.visibility === 'private' ? Visibility.PRIVATE : Visibility.HOUSEHOLD,
        ...(owner ? { personUserId: owner } : {}),
        ...(labour ? { labourAmount: labour } : {}),
        ...(paid ? { paidOn: paid } : {}),
      }
    },
    send: async (req) => {
      await create.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: messages,
  })
  const { control, watch } = f.form
  const category = watch('category')
  const perPerson = hasFlag(cat.entry(cat.data?.categories, category), FLAG.perPerson)
  const partial = hasFlag(cat.entry(cat.data?.categories, category), FLAG.qualifyingPart)
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('items.kind')}
      icon="receipt"
      title={t('add.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('add.submit')}
      error={f.error}
      testId="tax-item-form"
    >
      <SelectCtl
        control={control}
        name="category"
        label={t('add.category')}
        errors={f.errors}
        options={pickable(cat.data?.categories ?? []).map((c) => ({ id: c.key, label: c.label }))}
      />
      <SelectCtl
        control={control}
        name="personUserId"
        label={t('add.person')}
        errors={f.errors}
        options={[
          ...(perPerson ? [] : [{ id: HOUSEHOLD, label: t('person.household') }]),
          ...ov.persons.map((p) => ({
            id: p.userId,
            label: p.displayName || (p.isMe ? t('persons.me') : t('who.spouse')),
          })),
        ]}
      />
      <TextCtl
        control={control}
        name="description"
        label={t('add.description')}
        errors={f.errors}
        maxLength={300}
      />
      <MoneyCtl control={control} name="amount" label={t('add.amount')} errors={f.errors} />
      {partial && (
        <MoneyCtl
          control={control}
          name="labourAmount"
          label={t('add.labour')}
          errors={f.errors}
          optional
        />
      )}
      <DateCtl control={control} name="paidOn" label={t('add.paidOn')} errors={f.errors} optional />
      <SelectCtl
        control={control}
        name="visibility"
        label={t('add.visibility')}
        errors={f.errors}
        options={[
          { id: 'household', label: t('visibility.household') },
          { id: 'private', label: t('visibility.private') },
        ]}
      />
    </FormDrawer>
  )
}

interface EditValues {
  description: string
  amount: string
  deductibleShare: string
  labourAmount: string
  visibility: 'household' | 'private'
}

function EditItemForm({
  t,
  it,
  open,
  onClose,
}: {
  t: T
  it: TaxItem | undefined
  open: boolean
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { locale } = useLocale()
  const invalidate = useInvalidateTax()
  const update = useMutation(TaxService.method.updateTaxItem)
  // A category of which only a part counts (DE §35a: the labour share) asks for that part.
  const partial = hasFlag(cat.entry(cat.data?.categories, it?.category ?? ''), FLAG.qualifyingPart)
  const f = useObligationForm({
    open,
    deps: [it?.id],
    initial: (): EditValues => ({
      description: it?.description ?? '',
      amount: it ? decimal(amt(it.amount), locale) : '',
      deductibleShare: it ? decimal(String(Number(it.deductibleShare) * 100), locale) : '100',
      labourAmount: it?.labourAmount ? decimal(amt(it.labourAmount), locale) : '',
      visibility: it?.visibility === Visibility.PRIVATE ? 'private' : 'household',
    }),
    schema: UpdateTaxItemRequestSchema,
    toRequest: (v: EditValues): MessageInitShape<typeof UpdateTaxItemRequestSchema> => {
      const share = shareOf(v.deductibleShare)
      const labour = partial ? optionalAmount(v.labourAmount) : undefined
      return {
        id: it?.id ?? '',
        description: v.description.trim(),
        amount: amountOf(v.amount),
        visibility: v.visibility === 'private' ? Visibility.PRIVATE : Visibility.HOUSEHOLD,
        ...(share !== undefined ? { deductibleShare: share } : {}),
        ...(labour ? { labourAmount: labour } : {}),
      }
    },
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: messages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('items.kind')}
      icon="receipt"
      title={t('items.editTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('items.save')}
      error={f.error}
      testId="tax-item-edit"
    >
      <TextCtl
        control={control}
        name="description"
        label={t('add.description')}
        errors={f.errors}
        maxLength={300}
      />
      <MoneyCtl control={control} name="amount" label={t('add.amount')} errors={f.errors} />
      <TextCtl
        control={control}
        name="deductibleShare"
        label={t('items.sharePct')}
        errors={f.errors}
        inputMode="decimal"
      />
      {partial && (
        <MoneyCtl
          control={control}
          name="labourAmount"
          label={t('add.labour')}
          errors={f.errors}
          optional
        />
      )}
      <SelectCtl
        control={control}
        name="visibility"
        label={t('add.visibility')}
        errors={f.errors}
        options={[
          { id: 'household', label: t('visibility.household') },
          { id: 'private', label: t('visibility.private') },
        ]}
      />
    </FormDrawer>
  )
}

function decimal(v: string, locale: string): string {
  const n = Number(v)
  const s = Number.isInteger(n) ? String(n) : String(Number(n.toFixed(4)))
  return localizeDecimal(s, locale)
}

// A share in percent as typed («80», «80,5») as the request's fraction ("0.8"); what cannot be
// read goes as typed for the rule to name.
function shareOf(text: string): string | undefined {
  const v = text.trim().replace(',', '.')
  if (v === '') return undefined
  const n = Number(v)
  if (!Number.isFinite(n) || n < 0 || n > 100) return `?${text}`
  return String(Number((n / 100).toFixed(4)))
}
