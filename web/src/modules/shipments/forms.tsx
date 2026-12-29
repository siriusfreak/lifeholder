import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useRef } from 'react'
import { enumName } from '../../api/restShape.ts'
import {
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  AddShipmentRequestSchema,
  Carrier,
  CarrierSchema,
  DeliverySource,
  type Purchase,
  type Return,
  ReturnAction,
  StartReturnRequestSchema,
  UpdatePurchaseRequestSchema,
} from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { messages } from './i18n.ts'
import { parcelMessages } from './parcelMessages.ts'
import { purchaseTitle, returnTitle, ShipmentService, useInvalidateShipments } from './queries.ts'
import s from './warranty.module.css'

// ---- a return ----

interface ReturnValues {
  item: string
  expectedAmount: string
}

// «Оформить возврат»: what goes back (one of the order's items, or the whole order) and the money
// expected; the refund is then matched against the credits.
export function StartReturnForm({
  purchase: p,
  onClose,
}: {
  purchase: Purchase | null
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateShipments()
  const start = useMutation(ShipmentService.method.startReturn)
  const f = useObligationForm({
    open: p !== null,
    deps: [p?.id],
    initial: (): ReturnValues => ({
      item: p && p.items.length === 1 ? (p.items[0] ?? '') : '',
      expectedAmount:
        p && p.items.length <= 1 && p.total ? decimalText(p.total.amount, locale) : '',
    }),
    schema: StartReturnRequestSchema,
    toRequest: (v: ReturnValues) => ({
      orderId: p?.id ?? '',
      item: v.item.trim() || undefined,
      expectedAmount: optionalAmount(v.expectedAmount),
    }),
    send: async (req) => {
      await start.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={p !== null}
      onClose={onClose}
      kind={t('returns.title')}
      icon="undo"
      title={p ? t('start.title', { title: purchaseTitle(p) }) : ''}
      onSubmit={f.save}
      submitLabel={t('start.submit')}
      submitting={f.submitting}
      error={f.error}
      testId="return-form"
    >
      <TextCtl
        control={control}
        errors={f.errors}
        name="item"
        label={t('start.item')}
        maxLength={300}
        {...(p && p.items.length > 1 ? { description: p.items.join(' · ') } : {})}
      />
      <MoneyCtl
        control={control}
        errors={f.errors}
        name="expectedAmount"
        label={t('start.amount')}
        optional
      />
    </FormDrawer>
  )
}

// ---- a purchase's dates ----

interface PurchaseValues {
  deliveredOn: string
  garantieMonths: string
}

// «Дата доставки и гарантия…»: the delivery day when the parcels do not know it (empty takes it
// from the parcels again) and the manufacturer's Garantie in months (0 removes it).
export function PurchaseForm({
  purchase: p,
  onClose,
}: {
  purchase: Purchase | null
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateShipments()
  const update = useMutation(ShipmentService.method.updatePurchase)
  const manual = p?.delivery === DeliverySource.MANUAL
  const f = useObligationForm({
    open: p !== null,
    deps: [p?.id],
    initial: (): PurchaseValues => ({
      deliveredOn: manual ? (p?.deliveredOn ?? '') : '',
      garantieMonths: String(p?.garantieMonths ?? 0),
    }),
    schema: UpdatePurchaseRequestSchema,
    toRequest: (v: PurchaseValues) => {
      const m = Number(v.garantieMonths)
      const months =
        v.garantieMonths.trim() !== '' && Number.isInteger(m) && m !== p?.garantieMonths
          ? m
          : undefined
      const delivered = optionalDate(v.deliveredOn)
      return {
        id: p?.id ?? '',
        garantieMonths: months,
        deliveredOn: delivered && delivered !== p?.deliveredOn ? delivered : undefined,
        resetDeliveredOn: !delivered && manual,
      }
    },
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={p !== null}
      onClose={onClose}
      kind={t('purchases.title')}
      icon="calendar"
      title={p ? t('edit.title', { title: purchaseTitle(p) }) : ''}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      testId="purchase-edit-form"
    >
      <DateCtl
        control={control}
        errors={f.errors}
        name="deliveredOn"
        label={t('edit.delivered')}
        description={t('edit.resetHint')}
        optional
      />
      <TextCtl
        control={control}
        errors={f.errors}
        name="garantieMonths"
        label={t('edit.garantie')}
        description={t('edit.garantieHint')}
        inputMode="numeric"
      />
    </FormDrawer>
  )
}

// ---- the refund ----

// «Деньги пришли…»: which credit is the refund (the booking closes the return), or that it went to
// an account the app does not see.
export function RefundForm({ ret, onClose }: { ret: Return | null; onClose: () => void }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateShipments()
  const q = useQuery(
    ShipmentService.method.listRefundCandidates,
    { id: ret?.id ?? '' },
    { enabled: ret !== null },
  )
  const decide = useMutation(ShipmentService.method.decideReturn, {
    onSuccess: () => onClose(),
    onSettled: () => invalidate(),
  })
  const pick = (transactionId?: string) =>
    ret &&
    decide.mutate({
      id: ret.id,
      action: ReturnAction.REFUNDED,
      ...(transactionId ? { transactionId } : {}),
    })
  const items = q.data?.items ?? []
  return (
    <FormDrawer
      open={ret !== null}
      onClose={() => {
        decide.reset()
        onClose()
      }}
      kind={t('returns.title')}
      icon="cash"
      title={t('pick.title')}
      submitLabel={t('pick.none')}
      submitting={decide.isPending}
      onSubmit={() => pick()}
      error={decide.error ? t('failed', { reason: errorText(decide.error) }) : undefined}
      testId="credit-picker"
    >
      {ret && <p className={s.muted}>{returnTitle(ret)}</p>}
      {q.isPending ? (
        <p className={s.muted}>{t('pick.loading')}</p>
      ) : items.length === 0 ? (
        <p className={s.muted}>{t('pick.empty')}</p>
      ) : (
        <ul className={s.plain}>
          {items.map((c) => (
            <li key={c.transactionId}>
              <button
                type="button"
                className={s.credit}
                disabled={decide.isPending}
                aria-label={t('pick.choose', {
                  amount: fmt.money(c.amount?.amount ?? '0', c.currency || 'EUR'),
                  date: fmt.date(c.bookingDate),
                  name: c.name,
                })}
                onClick={() => pick(c.transactionId)}
                data-testid="credit-option"
              >
                <span className={s.date}>{fmt.date(c.bookingDate)}</span>
                <span className={s.grow}>
                  <span>{c.name}</span>
                  <span className={s.muted}>{c.accountName}</span>
                </span>
                <span className={s.mono}>
                  {fmt.money(c.amount?.amount ?? '0', c.currency || 'EUR')}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </FormDrawer>
  )
}

// ---- a parcel ----

interface ParcelValues {
  trackingNumber: string
  carrier: Carrier
  label: string
  shop: string
  orderRef: string
  visibility: Visibility
}

// «Отследить посылку»: the tracking number (its carrier is recognised from it, or picked), what is
// inside, the order it belongs to and who sees it. The number is only ever sent to its carrier.
export function ParcelForm({
  open,
  onClose,
  onAdded,
}: {
  open: boolean
  onClose: () => void
  onAdded: (id: string) => void
}) {
  const t = useT(parcelMessages)
  const invalidate = useInvalidateShipments()
  const add = useMutation(ShipmentService.method.addShipment)
  const added = useRef('')
  const carriers = useQuery(
    ShipmentService.method.listCarriers,
    {},
    { enabled: open, staleTime: Number.POSITIVE_INFINITY },
  )
  const f = useObligationForm({
    open,
    initial: (): ParcelValues => ({
      trackingNumber: '',
      carrier: Carrier.UNSPECIFIED,
      label: '',
      shop: '',
      orderRef: '',
      visibility: Visibility.PRIVATE,
    }),
    schema: AddShipmentRequestSchema,
    toRequest: (v: ParcelValues) => ({
      trackingNumber: v.trackingNumber.replace(/[\s\-./]/g, ''),
      carrier: v.carrier === Carrier.UNSPECIFIED ? undefined : v.carrier,
      label: v.label.trim() || undefined,
      visibility: v.visibility,
      ...(v.shop.trim() && v.orderRef.trim()
        ? { shop: v.shop.trim(), orderRef: v.orderRef.trim() }
        : {}),
    }),
    send: async (req) => {
      const res = await add.mutateAsync(req)
      await invalidate()
      added.current = res.shipment?.id ?? ''
    },
    // The parcel opens in its drawer (a number tracked already opens the one there is).
    onDone: () => (added.current ? onAdded(added.current) : onClose()),
  })
  const number = f.form.watch('trackingNumber').replace(/[\s\-./]/g, '')
  const detect = useQuery(
    ShipmentService.method.detectCarrier,
    { number },
    { enabled: open && number.length >= 6, staleTime: Number.POSITIVE_INFINITY },
  )
  const names = new Map((carriers.data?.items ?? []).map((c) => [c.id, c.name]))
  const detected = detect.data?.valid ? detect.data.carriers : undefined
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('list.label')}
      icon="box"
      title={t('add.title')}
      onSubmit={f.save}
      submitLabel={t('add.submit')}
      submitting={f.submitting}
      error={f.error}
      testId="shipment-add"
    >
      <TextCtl
        control={control}
        errors={f.errors}
        name="trackingNumber"
        label={t('add.number')}
        mono
        description={
          detected === undefined
            ? t('add.numberHint')
            : detected.length > 0
              ? t('add.detected', {
                  carriers: detected
                    .map((c) => names.get(c) ?? enumName(CarrierSchema, c))
                    .join(', '),
                })
              : t('add.notDetected')
        }
        testId="shipment-number"
      />
      <SelectCtl
        control={control}
        errors={f.errors}
        name="carrier"
        label={t('add.carrier')}
        options={[
          { id: Carrier.UNSPECIFIED, label: t('add.carrierAuto') },
          ...(carriers.data?.items ?? []).map((c) => ({ id: c.id, label: c.name })),
        ]}
      />
      <TextCtl
        control={control}
        errors={f.errors}
        name="label"
        label={t('add.label')}
        optional
        maxLength={120}
      />
      <FormRow>
        <TextCtl
          control={control}
          errors={f.errors}
          name="shop"
          label={t('add.shop')}
          optional
          maxLength={64}
        />
        <TextCtl
          control={control}
          errors={f.errors}
          name="orderRef"
          label={t('add.orderRef')}
          optional
          maxLength={64}
        />
      </FormRow>
      <SelectCtl
        control={control}
        errors={f.errors}
        name="visibility"
        label={t('add.visibility')}
        options={[
          { id: Visibility.PRIVATE, label: t('visibility.private') },
          { id: Visibility.HOUSEHOLD, label: t('visibility.household') },
        ]}
      />
    </FormDrawer>
  )
}
