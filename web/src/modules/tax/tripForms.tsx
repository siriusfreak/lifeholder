import type { MessageInitShape } from '@bufbuild/protobuf'
import {
  amountOf,
  CheckCtl,
  DateCtl,
  MoneyCtl,
  optionalAmount,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  AddTaxTripCostRequestSchema,
  CreateTaxTripRequestSchema,
  SetTaxWorkClaimRequestSchema,
  type Trip,
  TripCostKind,
  TripCostStatus,
  TripKind,
  type TripMove,
  type TripOverview,
  TripService,
  TripSource,
  UpdateTaxTripRequestSchema,
  WorkClaimKind,
  WorkClaimStatus,
} from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { decimalOf, editText, intOf, useTaxMutation } from './expenses.tsx'
import { amt } from './rpc.ts'
import { tripMessages } from './tripsI18n.ts'

export type TT = TFunction<MessageKey<typeof tripMessages>>

// The five editors of «Расходы → Поездки» as form drawers (PLAN §3 stage 7, in place of the inline
// forms): a trip (new or changed), a cost of a trip or a move, the Bewerbungskosten figures, a
// move's figures and a new move. Each is checked by its request's protovalidate rules.

// A whole number field: what cannot be read goes as -1, so the request's range rule names it.
const count = (text: string, empty = 0) => {
  if (text.trim() === '') return empty
  const n = intOf(text)
  return Number.isNaN(n) ? -1 : n
}

interface TripValues {
  startOn: string
  endOn: string
  title: string
  destination: string
  rateKey: string
  kind: 'business' | 'interview'
  carKm: string
  breakfasts: string
  lunches: string
  dinners: string
  hotelBreakfast: boolean
  reimbursementKnown: boolean
  reimbursedTravel: string
  reimbursedMeals: string
  note: string
}

const DOMESTIC = '-'

export function TripForm({
  t,
  year,
  overview,
  trip,
  open,
  onClose,
}: {
  t: TT
  year: number
  overview: TripOverview
  // The trip to change; a new one without.
  trip: Trip | undefined
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const create = useTaxMutation(TripService.method.createTaxTrip)
  const update = useTaxMutation(TripService.method.updateTaxTrip)
  // A calendar trip's days are the calendar's.
  const datesEditable = !trip || trip.source === TripSource.MANUAL
  const f = useObligationForm({
    open,
    deps: [trip?.id],
    initial: (): TripValues => ({
      startOn: trip?.startOn ?? '',
      endOn: trip?.endOn ?? '',
      title: trip?.title ?? '',
      destination: trip?.destination ?? '',
      rateKey: trip?.rateKey || DOMESTIC,
      kind: trip?.kind === TripKind.INTERVIEW ? 'interview' : 'business',
      carKm: editText(trip?.carKm, locale, true),
      breakfasts: trip?.breakfasts ? String(trip.breakfasts) : '',
      lunches: trip?.lunches ? String(trip.lunches) : '',
      dinners: trip?.dinners ? String(trip.dinners) : '',
      hotelBreakfast: trip?.hotelBreakfast ?? false,
      reimbursementKnown: trip?.reimbursementKnown ?? false,
      reimbursedTravel: editText(amt(trip?.reimbursedTravel), locale, true),
      reimbursedMeals: editText(amt(trip?.reimbursedMeals), locale, true),
      note: trip?.note ?? '',
    }),
    schema: trip ? UpdateTaxTripRequestSchema : CreateTaxTripRequestSchema,
    toRequest: (
      v: TripValues,
    ):
      | MessageInitShape<typeof UpdateTaxTripRequestSchema>
      | MessageInitShape<typeof CreateTaxTripRequestSchema> => {
      const fields = {
        title: v.title.trim(),
        destination: v.destination.trim(),
        rateKey: v.rateKey === DOMESTIC ? '' : v.rateKey,
        kind: v.kind === 'interview' ? TripKind.INTERVIEW : TripKind.BUSINESS,
        carKm: decimalOf(v.carKm) ?? '0',
        breakfasts: count(v.breakfasts),
        lunches: count(v.lunches),
        dinners: count(v.dinners),
        hotelBreakfast: v.hotelBreakfast,
        reimbursementKnown: v.reimbursementKnown,
        reimbursedTravel: v.reimbursementKnown ? (optionalAmount(v.reimbursedTravel) ?? '0') : '0',
        reimbursedMeals: v.reimbursementKnown ? (optionalAmount(v.reimbursedMeals) ?? '0') : '0',
        note: v.note.trim(),
        ...(datesEditable ? { startOn: v.startOn || '?', endOn: v.endOn || v.startOn || '?' } : {}),
      }
      return trip ? { id: trip.id, ...fields } : { year, ...fields }
    },
    send: async (req) => {
      if (trip) await update.mutateAsync(req as MessageInitShape<typeof UpdateTaxTripRequestSchema>)
      else await create.mutateAsync(req as MessageInitShape<typeof CreateTaxTripRequestSchema>)
    },
    onDone: onClose,
    // The server names a wrong order of the days «dates».
    fields: { dates: 'endOn' },
    check: (v) => {
      const km = decimalOf(v.carKm)
      return {
        ...(datesEditable && v.startOn && v.endOn && v.endOn < v.startOn
          ? { endOn: t('form.endBeforeStart') }
          : {}),
        ...(km !== undefined && !(Number(km) >= 0) ? { carKm: t('form.kmRange') } : {}),
      }
    },
    errors: tripMessages,
  })
  const { control, watch } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('trip.kind')}
      icon="calendar"
      title={trip ? t('form.editTitle') : t('form.newTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('form.save')}
      error={f.error}
      testId={trip ? 'tax-trip-form' : 'tax-trip-new'}
    >
      {datesEditable && (
        <>
          <DateCtl control={control} name="startOn" label={t('form.start')} errors={f.errors} />
          <DateCtl
            control={control}
            name="endOn"
            label={t('form.end')}
            errors={f.errors}
            optional
          />
        </>
      )}
      <TextCtl
        control={control}
        name="destination"
        label={t('form.destination')}
        errors={f.errors}
        maxLength={200}
        testId="tax-trip-destination"
      />
      <TextCtl
        control={control}
        name="title"
        label={t('form.title')}
        errors={f.errors}
        maxLength={200}
        optional
      />
      <SelectCtl
        control={control}
        name="rateKey"
        label={t('form.country')}
        errors={f.errors}
        options={[
          { id: DOMESTIC, label: t('trip.domestic') },
          // Public per-diem rates: numbers, not the person's money (no privacy mask).
          ...overview.rates.map((r) => ({
            id: r.key,
            label: `${r.key} (${amt(r.full)}/${amt(r.partial)} €)`,
          })),
        ]}
      />
      <SelectCtl
        control={control}
        name="kind"
        label={t('form.kind')}
        errors={f.errors}
        options={[
          { id: 'business', label: t('trip.kind.business') },
          { id: 'interview', label: t('trip.kind.interview') },
        ]}
      />
      <TextCtl
        control={control}
        name="carKm"
        label={t('form.carKm')}
        errors={f.errors}
        inputMode="decimal"
        optional
      />
      <TextCtl
        control={control}
        name="breakfasts"
        label={t('form.breakfastsN')}
        errors={f.errors}
        inputMode="numeric"
        optional
      />
      <TextCtl
        control={control}
        name="lunches"
        label={t('form.lunchesN')}
        errors={f.errors}
        inputMode="numeric"
        optional
      />
      <TextCtl
        control={control}
        name="dinners"
        label={t('form.dinnersN')}
        errors={f.errors}
        inputMode="numeric"
        optional
      />
      <CheckCtl control={control} name="hotelBreakfast" label={t('form.hotelBreakfast')} />
      <CheckCtl control={control} name="reimbursementKnown" label={t('form.reimbKnown')} />
      {watch('reimbursementKnown') && (
        <>
          <MoneyCtl
            control={control}
            name="reimbursedTravel"
            label={t('form.reimbTravel')}
            errors={f.errors}
            optional
          />
          <MoneyCtl
            control={control}
            name="reimbursedMeals"
            label={t('form.reimbMeals')}
            errors={f.errors}
            optional
          />
        </>
      )}
      <TextCtl
        control={control}
        name="note"
        label={t('form.note')}
        errors={f.errors}
        maxLength={1000}
        optional
        multiline
      />
    </FormDrawer>
  )
}

interface CostValues {
  kind: 'transport' | 'lodging' | 'other' | 'reimbursement' | 'removal'
  label: string
  on: string
  amount: string
}

const COST_KIND: Record<CostValues['kind'], TripCostKind> = {
  transport: TripCostKind.TRANSPORT,
  lodging: TripCostKind.LODGING,
  other: TripCostKind.OTHER,
  reimbursement: TripCostKind.REIMBURSEMENT,
  removal: TripCostKind.REMOVAL,
}

// A cost added by hand to a trip (tripId) or to a move (claimId).
export function CostForm({
  t,
  target,
  open,
  onClose,
}: {
  t: TT
  target: { tripId?: string; claimId?: string; day: string } | undefined
  open: boolean
  onClose: () => void
}) {
  const add = useTaxMutation(TripService.method.addTaxTripCost)
  const kinds: CostValues['kind'][] = target?.claimId
    ? ['removal', 'other']
    : ['transport', 'lodging', 'other', 'reimbursement']
  const f = useObligationForm({
    open,
    deps: [target?.tripId, target?.claimId],
    initial: (): CostValues => ({
      kind: kinds[0] ?? 'transport',
      label: '',
      on: target?.day ?? '',
      amount: '',
    }),
    schema: AddTaxTripCostRequestSchema,
    toRequest: (v: CostValues): MessageInitShape<typeof AddTaxTripCostRequestSchema> => ({
      ...(target?.tripId ? { tripId: target.tripId } : {}),
      ...(target?.claimId ? { claimId: target.claimId } : {}),
      kind: COST_KIND[v.kind],
      label: v.label.trim(),
      ...(v.on ? { on: v.on } : {}),
      amount: amountOf(v.amount),
      status: TripCostStatus.LINKED,
    }),
    send: (req) => add.mutateAsync(req),
    onDone: onClose,
    // The server needs the day and the amount (AddTripCost).
    check: (v) => ({
      on: v.on ? undefined : t('form.required'),
      amount: v.amount.trim() ? undefined : t('form.required'),
    }),
    errors: tripMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('trip.kind')}
      icon="receipt"
      title={t('cost.addTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('cost.add')}
      error={f.error}
      testId="tax-cost-form"
    >
      <SelectCtl
        control={control}
        name="kind"
        label={t('form.costKind')}
        errors={f.errors}
        options={kinds.map((k) => ({ id: k, label: t(`cost.kind.${k}`) }))}
      />
      <TextCtl
        control={control}
        name="label"
        label={t('form.label')}
        errors={f.errors}
        maxLength={200}
        optional
      />
      <DateCtl control={control} name="on" label={t('form.date')} errors={f.errors} />
      <MoneyCtl control={control} name="amount" label={t('form.amount')} errors={f.errors} />
    </FormDrawer>
  )
}

interface AppValues {
  count: string
  rate: string
  extra: string
}

// The Bewerbungskosten figures: how many applications count, the rate per application and the
// person's own costs.
export function ApplicationsForm({
  t,
  year,
  overview,
  open,
  onClose,
}: {
  t: TT
  year: number
  overview: TripOverview
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const set = useTaxMutation(TripService.method.setTaxWorkClaim)
  const a = overview.applications
  const f = useObligationForm({
    open,
    initial: (): AppValues => ({
      count: String(a?.count ?? 0),
      rate: editText(amt(a?.rate), locale),
      extra: editText(amt(a?.claim?.extra), locale, true),
    }),
    schema: SetTaxWorkClaimRequestSchema,
    toRequest: (v: AppValues): MessageInitShape<typeof SetTaxWorkClaimRequestSchema> => ({
      year,
      kind: WorkClaimKind.APPLICATION,
      count: count(v.count),
      rate: optionalAmount(v.rate) ?? '0',
      extra: optionalAmount(v.extra) ?? '0',
    }),
    send: (req) => set.mutateAsync(req),
    onDone: onClose,
    errors: tripMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('app.title')}
      icon="file"
      title={t('app.formTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('form.save')}
      error={f.error}
      testId="tax-app-form"
    >
      <TextCtl
        control={control}
        name="count"
        label={t('app.count')}
        description={t('app.detected', { n: a?.detected ?? 0, i: a?.interviews ?? 0 })}
        errors={f.errors}
        inputMode="numeric"
        testId="tax-app-count"
      />
      <MoneyCtl control={control} name="rate" label={t('app.rate')} errors={f.errors} />
      <MoneyCtl control={control} name="extra" label={t('app.extra')} errors={f.errors} optional />
    </FormDrawer>
  )
}

interface MoveValues {
  day: string
  persons: string
  extra: string
}

// A move's figures (move set) or a new move by its date (move undefined).
export function MoveForm({
  t,
  year,
  move,
  open,
  onClose,
}: {
  t: TT
  year: number
  move: TripMove | undefined
  open: boolean
  onClose: () => void
}) {
  const { locale, fmt } = useLocale()
  const set = useTaxMutation(TripService.method.setTaxWorkClaim)
  const f = useObligationForm({
    open,
    deps: [move?.key],
    initial: (): MoveValues => ({
      day: move?.key ?? '',
      persons: String(move?.persons ?? 1),
      extra: editText(amt(move?.claim?.extra), locale, true),
    }),
    schema: SetTaxWorkClaimRequestSchema,
    toRequest: (v: MoveValues): MessageInitShape<typeof SetTaxWorkClaimRequestSchema> =>
      move
        ? {
            year,
            kind: WorkClaimKind.MOVE,
            key: move.key,
            persons: count(v.persons, 1),
            extra: optionalAmount(v.extra) ?? '0',
          }
        : {
            year,
            kind: WorkClaimKind.MOVE,
            key: v.day || '?',
            status: WorkClaimStatus.ACCEPTED,
            persons: count(v.persons, 1),
          },
    send: (req) => set.mutateAsync(req),
    onDone: onClose,
    errors: tripMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('move.title')}
      icon="box"
      title={move ? t('move.date', { date: fmt.date(move.key) }) : t('move.newTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={move ? t('form.save') : t('move.add')}
      error={f.error}
      testId={move ? 'tax-move-form' : 'tax-move-new'}
    >
      {!move && (
        <DateCtl
          control={control}
          name="day"
          label={t('move.addDate')}
          errors={f.errors}
          min={`${year}-01-01`}
          max={`${year}-12-31`}
        />
      )}
      <TextCtl
        control={control}
        name="persons"
        label={t('move.persons')}
        errors={f.errors}
        inputMode="numeric"
      />
      {move && (
        <MoneyCtl
          control={control}
          name="extra"
          label={t('move.extra')}
          errors={f.errors}
          optional
        />
      )}
    </FormDrawer>
  )
}
