import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useRef, useState } from 'react'
import {
  CheckCtl,
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  optionalDecimal,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  CandidateKind,
  type Category,
  CreateInventoryItemRequestSchema,
  type Hausrat,
  type Item,
  PolicyKind,
  SaveInventoryHausratRequestSchema,
  SuggestionField,
  UpdateInventoryItemRequestSchema,
  WarrantySource,
} from '../../gen/lifeholder/inventory/v1/inventory_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import s from './inventory.module.css'
import {
  CATEGORIES,
  categoryName,
  defaultValuable,
  InventoryService,
  policyLabel,
  useInvalidateInventory,
} from './queries.ts'

// ---- a thing ----

interface ItemValues {
  name: string
  room: string
  category: Category
  valuable: boolean
  quantity: string
  merchant: string
  brand: string
  model: string
  serialNo: string
  purchasedOn: string
  purchasePrice: string
  replacementValue: string
  warrantyUntil: string
  garantieUntil: string
  notes: string
  disposedOn: string
  private: boolean
}

// «Добавить вещь» / «Изменить»: the thing with its room and category, the price and the Neuwert,
// the serial number, the warranty dates; a new one may be the person's own (private). An edit
// sends every field (the server replaces them).
export function ItemForm({
  open,
  item,
  rooms,
  onClose,
  onCreated,
}: {
  open: boolean
  item?: Item | undefined
  rooms: readonly string[]
  onClose: () => void
  onCreated?: (id: string) => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateInventory()
  const create = useMutation(InventoryService.method.createInventoryItem)
  const created = useRef('')
  const update = useMutation(InventoryService.method.updateInventoryItem)
  const it = item
  const dec = (v: string | undefined) => decimalText(v, locale)
  const fields = (v: ItemValues) => ({
    name: v.name.trim(),
    room: v.room.trim(),
    category: v.category,
    valuable: v.valuable,
    quantity: /^\d+$/.test(v.quantity.trim()) ? Number(v.quantity) : 0,
    merchant: v.merchant,
    brand: v.brand,
    model: v.model,
    serialNo: v.serialNo,
    purchasedOn: optionalDate(v.purchasedOn),
    purchasePrice: optionalAmount(v.purchasePrice),
    replacementValue: optionalAmount(v.replacementValue),
    warrantyUntil: optionalDate(v.warrantyUntil),
    garantieUntil: optionalDate(v.garantieUntil),
    notes: v.notes,
    ...(it
      ? { disposedOn: optionalDate(v.disposedOn) }
      : { visibility: v.private ? Visibility.PRIVATE : Visibility.HOUSEHOLD }),
  })
  const f = useObligationForm({
    open,
    deps: [it?.id],
    initial: (): ItemValues => ({
      name: it?.name ?? '',
      room: it?.room ?? '',
      category: it?.category ?? (CATEGORIES.at(-1) as Category),
      valuable: it?.valuable ?? false,
      quantity: String(it?.quantity ?? 1),
      merchant: it?.merchant ?? '',
      brand: it?.brand ?? '',
      model: it?.model ?? '',
      serialNo: it?.serialNo ?? '',
      purchasedOn: it?.purchasedOn ?? '',
      purchasePrice: dec(it?.purchasePrice?.amount),
      replacementValue: dec(it?.replacementValue?.amount),
      warrantyUntil: it?.warrantyUntil ?? '',
      garantieUntil: it?.garantieUntil ?? '',
      notes: it?.notes ?? '',
      disposedOn: it?.disposedOn ?? '',
      private: false,
    }),
    schema: it ? UpdateInventoryItemRequestSchema : CreateInventoryItemRequestSchema,
    strip: 'item',
    toRequest: (v: ItemValues) => (it ? { id: it.id, item: fields(v) } : { item: fields(v) }),
    send: async (req) => {
      if (it) await update.mutateAsync(req as never)
      else {
        const res = await create.mutateAsync(req as never)
        created.current = res.item?.id ?? ''
      }
      await invalidate()
    },
    // A new thing opens in its drawer.
    onDone: () => (created.current && onCreated ? onCreated(created.current) : onClose()),
  })
  const { control, setValue } = f.form
  const e = f.errors
  // A new jewellery, watch or art item is a Wertsache unless the person says otherwise.
  const category = f.form.watch('category')
  useEffect(() => {
    if (!it) setValue('valuable', defaultValuable(category))
  }, [category, it, setValue])
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('nav.title')}
      icon="sofa"
      title={it ? it.name : t('form.titleNew')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      width={560}
      testId="inv-form"
    >
      {it && !it.mine && <p className={s.muted}>{t('form.partnerNote')}</p>}
      <TextCtl control={control} errors={e} name="name" label={t('form.name')} maxLength={200} />
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="room"
          label={t('form.room')}
          optional
          {...(rooms.length > 0 ? { description: rooms.join(', ') } : {})}
        />
        <SelectCtl
          control={control}
          errors={e}
          name="category"
          label={t('form.category')}
          options={CATEGORIES.map((c) => ({ id: c, label: t(`cat.${categoryName(c)}`) }))}
        />
      </FormRow>
      <FormRow>
        <MoneyCtl
          control={control}
          errors={e}
          name="purchasePrice"
          label={t('form.price')}
          optional
        />
        <MoneyCtl
          control={control}
          errors={e}
          name="replacementValue"
          label={t('form.replacement')}
          description={t('form.replacementHint')}
          optional
        />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="quantity"
          label={t('form.quantity')}
          inputMode="numeric"
        />
        <DateCtl
          control={control}
          errors={e}
          name="purchasedOn"
          label={t('form.purchasedOn')}
          optional
        />
      </FormRow>
      <FormRow>
        <TextCtl control={control} errors={e} name="brand" label={t('form.brand')} optional />
        <TextCtl control={control} errors={e} name="model" label={t('form.model')} optional />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="serialNo"
          label={t('form.serial')}
          optional
          mono
        />
        <TextCtl control={control} errors={e} name="merchant" label={t('form.merchant')} optional />
      </FormRow>
      <FormRow>
        <DateCtl
          control={control}
          errors={e}
          name="warrantyUntil"
          label={t('form.warranty')}
          optional
        />
        <DateCtl
          control={control}
          errors={e}
          name="garantieUntil"
          label={t('form.garantie')}
          optional
        />
      </FormRow>
      {it?.warrantySource === WarrantySource.ORDER && (
        <p className={s.muted}>{t('form.fromOrder')}</p>
      )}
      <Checkbox isSelected={f.form.watch('valuable')} onChange={(on) => setValue('valuable', on)}>
        {t('form.valuable')}
      </Checkbox>
      <TextCtl
        control={control}
        errors={e}
        name="notes"
        label={t('form.notes')}
        multiline
        maxLength={2000}
        optional
      />
      {it ? (
        <DateCtl
          control={control}
          errors={e}
          name="disposedOn"
          label={t('form.disposed')}
          optional
        />
      ) : (
        <CheckCtl control={control} name="private" label={t('form.private')} />
      )}
    </FormDrawer>
  )
}

// ---- the Hausrat facts ----

interface HausratValues {
  insuredSum: string
  livingAreaM2: string
  perM2: string
  valuablesCapPct: string
  policy: string
  verzicht: boolean
  sumDoc: string
  areaDoc: string
}

const NO_POLICY = 'none'

// «Настроить проверку»: the Versicherungssumme and the living area (also taken from the policy a
// suggestion names), the € per m² of the rule, the Wertsachen limit, the policy and whether it
// has the Unterversicherungsverzicht.
export function HausratForm({
  open,
  h,
  apply,
  onClose,
}: {
  open: boolean
  h: Hausrat
  // A suggestion to fill in (the sum or the area a policy document names).
  apply?: { field: SuggestionField; value: string; documentId: string } | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateInventory()
  const save = useMutation(InventoryService.method.saveInventoryHausrat)
  const dec = (v: string | undefined) => decimalText(v, locale)
  const f = useObligationForm({
    open,
    deps: [apply?.value],
    initial: (): HausratValues => ({
      insuredSum:
        apply?.field === SuggestionField.INSURED_SUM ? dec(apply.value) : dec(h.insuredSum?.amount),
      livingAreaM2:
        apply?.field === SuggestionField.LIVING_AREA_M2 ? dec(apply.value) : dec(h.livingAreaM2),
      perM2: dec(h.perM2),
      valuablesCapPct: dec(h.valuablesCapPct),
      policy: h.contractId ?? h.insuranceId ?? NO_POLICY,
      verzicht: h.verzicht,
      sumDoc:
        apply?.field === SuggestionField.INSURED_SUM ? apply.documentId : (h.sumDocumentId ?? ''),
      areaDoc:
        apply?.field === SuggestionField.LIVING_AREA_M2
          ? apply.documentId
          : (h.areaDocumentId ?? ''),
    }),
    schema: SaveInventoryHausratRequestSchema,
    toRequest: (v: HausratValues) => {
      const policy = h.policies.find((p) => p.id === v.policy)
      const sum = optionalAmount(v.insuredSum)
      const area = optionalDecimal(v.livingAreaM2)
      return {
        insuredSum: sum,
        sumDocumentId: sum && v.sumDoc ? v.sumDoc : undefined,
        livingAreaM2: area,
        areaDocumentId: area && v.areaDoc ? v.areaDoc : undefined,
        perM2: optionalAmount(v.perM2),
        valuablesCapPct: optionalDecimal(v.valuablesCapPct),
        verzicht: v.verzicht,
        contractId: policy?.kind === PolicyKind.CONTRACT ? policy.id : undefined,
        insuranceId: policy?.kind === PolicyKind.INSURANCE ? policy.id : undefined,
      }
    },
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const e = f.errors
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('hausrat.title')}
      icon="shield"
      title={t('hausrat.setup')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      testId="inv-hausrat-form"
    >
      <FormRow>
        <MoneyCtl
          control={control}
          errors={e}
          name="insuredSum"
          label={t('hausrat.sum')}
          optional
        />
        <TextCtl
          control={control}
          errors={e}
          name="livingAreaM2"
          label={t('hausrat.area')}
          inputMode="decimal"
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl control={control} errors={e} name="perM2" label={t('hausrat.perM2')} />
        <TextCtl
          control={control}
          errors={e}
          name="valuablesCapPct"
          label={t('hausrat.cap')}
          inputMode="decimal"
        />
      </FormRow>
      {h.policies.length > 0 && (
        <SelectCtl
          control={control}
          errors={e}
          name="policy"
          label={t('hausrat.policy')}
          options={[
            { id: NO_POLICY, label: t('hausrat.policyNone') },
            ...h.policies.map((p) => ({ id: p.id, label: policyLabel(p) })),
          ]}
        />
      )}
      <CheckCtl control={control} name="verzicht" label={t('hausrat.verzicht')} />
    </FormDrawer>
  )
}

// ---- from purchases ----

// «Из покупок»: purchases from the tax register, the orders and the receipts that are not in the
// list yet; the ones picked are added, the person's own as shared or private (a payment from a
// shared account suggests shared).
export function ImportForm({ open, onClose }: { open: boolean; onClose: () => void }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateInventory()
  const min = 50
  const q = useQuery(InventoryService.method.listInventoryCandidates, { min }, { enabled: open })
  const run = useMutation(InventoryService.method.importInventoryCandidates, {
    onSettled: () => invalidate(),
  })
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set())
  const [shared, setShared] = useState<Record<string, boolean>>({})
  const items = q.data?.items ?? []
  const isShared = (key: string) => {
    const c = items.find((x) => x.key === key)
    return shared[key] ?? (c?.visibility === Visibility.HOUSEHOLD || c?.sharedPayment === true)
  }
  const toggle = (key: string) =>
    setPicked((p) => {
      const n = new Set(p)
      if (n.has(key)) n.delete(key)
      else n.add(key)
      return n
    })
  const submit = () => {
    const list = items.filter((c) => picked.has(c.key))
    if (list.length === 0) return
    run.mutate(
      {
        items: list.map((c) => ({
          key: c.key,
          visibility: c.mine
            ? isShared(c.key)
              ? Visibility.HOUSEHOLD
              : Visibility.PRIVATE
            : c.visibility,
        })),
      },
      { onSuccess: () => setPicked(new Set()) },
    )
  }
  const kindLabel = (k: CandidateKind) =>
    t(
      `import.kind.${k === CandidateKind.ORDER ? 'order' : k === CandidateKind.DOCUMENT ? 'document' : 'tax_line'}`,
    )
  return (
    <FormDrawer
      open={open}
      onClose={() => {
        run.reset()
        onClose()
      }}
      kind={t('import.title')}
      icon="box"
      title={`${t('import.title')} · ${t('import.min', { amount: fmt.money(min) })}`}
      submitLabel={t('import.run', { n: picked.size })}
      submitting={run.isPending || picked.size === 0}
      onSubmit={submit}
      error={run.error ? t('failed', { reason: errorText(run.error) }) : undefined}
      width={560}
      testId="inv-import"
    >
      <p className={s.muted}>{t('import.lead')}</p>
      {run.isSuccess && (
        <div className="notice" role="status" data-testid="inv-import-done">
          {t('import.done', { created: run.data.created, skipped: run.data.skipped })}
        </div>
      )}
      {q.isPending ? (
        <p className={s.muted}>{t('loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('error', { reason: errorText(q.error) })}
        </div>
      ) : items.length === 0 ? (
        <p className={s.muted} data-testid="inv-import-empty">
          {t('import.empty')}
        </p>
      ) : (
        <>
          <Checkbox
            isSelected={picked.size === items.length}
            isIndeterminate={picked.size > 0 && picked.size < items.length}
            onChange={(on) => setPicked(on ? new Set(items.map((c) => c.key)) : new Set())}
          >
            {t('import.selectAll')}
          </Checkbox>
          <ul className={s.plain}>
            {items.map((c) => (
              <li key={c.key} className={s.cand} data-testid="inv-candidate">
                <Checkbox isSelected={picked.has(c.key)} onChange={() => toggle(c.key)}>
                  {c.name}
                </Checkbox>
                <span className={s.muted}>
                  {[
                    c.merchant,
                    c.purchasedOn ? fmt.date(c.purchasedOn) : '',
                    kindLabel(c.kind),
                    c.documents > 0 ? t('import.docs', { n: c.documents }) : '',
                    c.price ? fmt.money(c.price.amount) : '',
                    c.quantity > 1 ? t('item.qty', { n: c.quantity }) : '',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                </span>
                {c.mine ? (
                  <Checkbox
                    isSelected={isShared(c.key)}
                    onChange={(on) => setShared((x) => ({ ...x, [c.key]: on }))}
                  >
                    {t('import.asHousehold')}
                    {c.sharedPayment ? ` (${t('import.sharedPayment')})` : ''}
                  </Checkbox>
                ) : (
                  <span className={s.muted}>{t('item.household')}</span>
                )}
              </li>
            ))}
          </ul>
        </>
      )}
    </FormDrawer>
  )
}
