import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  CheckCtl,
  DateCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  AddPermitDocumentRequestSchema,
  AddPermitHolderRequestSchema,
  AddPermitTripRequestSchema,
  SavePermitDocumentRequestSchema,
  SavePermitHolderRequestSchema,
  SavePermitTripRequestSchema,
} from '../../gen/lifeholder/permits/v1/permits_pb.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { NumberField } from '../../ui/kit/NumberField.tsx'
import { messages } from './i18n.ts'
import s from './permits.module.css'
import {
  DocKind,
  type Document,
  type Holder,
  KINDS,
  kindName,
  LEVELS,
  needsReturnChoice,
  PermitsService,
  RESIDENCE,
  type Trip,
  TripSource,
  useInvalidatePermits,
} from './queries.ts'

type T = TFunction<MessageKey<typeof messages>>

export function holderLabel(t: T, h: Pick<Holder, 'name' | 'isSelf'>): string {
  const name = h.name || t('unnamed')
  return h.isSelf ? `${name} (${t('you')})` : name
}

// ---- a document ----

interface DocValues {
  holderId: string
  kind: DocKind
  title: string
  country: string
  numberTail: string
  issuedOn: string
  expiresOn: string
  titleValidUntil: string
  unlimited: boolean
  legalBasis: string
  notes: string
}

function docValues(d: Document | null, holderId: string): DocValues {
  return {
    holderId: d?.holderId ?? holderId,
    kind: d?.kind ?? DocKind.PASSPORT,
    title: d?.title ?? '',
    country: d?.country ?? '',
    numberTail: d?.numberTail ?? '',
    issuedOn: d?.issuedOn ?? '',
    expiresOn: d?.expiresOn ?? '',
    titleValidUntil: d?.titleValidUntil ?? '',
    unlimited: d?.unlimited ?? false,
    legalBasis: d?.legalBasis ?? '',
    notes: d?.notes ?? '',
  }
}

function docInput(v: DocValues, d: Document | null) {
  const residence = RESIDENCE.has(v.kind)
  return {
    holderId: v.holderId,
    kind: v.kind,
    title: v.title.trim(),
    country: v.country.trim().toUpperCase(),
    numberTail: v.numberTail.trim(),
    issuedOn: v.issuedOn,
    expiresOn: v.expiresOn,
    titleValidUntil: residence && !v.unlimited ? v.titleValidUntil : '',
    unlimited: residence && v.unlimited,
    legalBasis: residence ? v.legalBasis.trim() : '',
    notes: v.notes.trim(),
    ...(d?.documentId ? { documentId: d.documentId } : {}),
  }
}

// «＋ Документ» and «Изменить» of a personal document: whose, what, the dates (a residence title
// has its own validity, may be unlimited and names its legal basis), the country, the last four
// characters of the number and a note. Saving a document read from a scan confirms it.
export function DocForm({
  open,
  doc,
  holders,
  onClose,
}: {
  open: boolean
  doc: Document | null
  holders: readonly Holder[]
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidatePermits()
  const add = useMutation(PermitsService.method.addPermitDocument)
  const save = useMutation(PermitsService.method.savePermitDocument)
  const first = holders.find((h) => h.isSelf)?.id ?? holders[0]?.id ?? ''
  const editing = doc !== null
  const addForm = useObligationForm({
    open: open && !editing,
    initial: () => docValues(null, first),
    schema: AddPermitDocumentRequestSchema,
    toRequest: (v: DocValues): MessageInitShape<typeof AddPermitDocumentRequestSchema> => ({
      document: docInput(v, null),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'document',
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [doc?.id],
    initial: () => docValues(doc, first),
    schema: SavePermitDocumentRequestSchema,
    toRequest: (v: DocValues): MessageInitShape<typeof SavePermitDocumentRequestSchema> => ({
      id: doc?.id ?? '',
      document: docInput(v, doc),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'document',
  })
  const f = editing ? editForm : addForm
  const { control, watch } = f.form
  const kind = watch('kind')
  const unlimited = watch('unlimited')
  const residence = RESIDENCE.has(kind)
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="id"
      title={editing ? t('form.editDoc') : t('form.newDoc')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('form.save')}
      error={f.error}
      testId="permits-doc-form"
    >
      <SelectCtl
        control={control}
        name="holderId"
        label={t('form.holder')}
        errors={f.errors}
        options={holders.map((h) => ({ id: h.id, label: holderLabel(t, h) }))}
      />
      <SelectCtl
        control={control}
        name="kind"
        label={t('form.kind')}
        errors={f.errors}
        options={KINDS.map((k) => ({ id: k, label: t(`kind.${kindName(k)}`) }))}
      />
      <DateCtl
        control={control}
        name="issuedOn"
        label={t('form.issued')}
        errors={f.errors}
        optional
      />
      <DateCtl
        control={control}
        name="expiresOn"
        label={t('form.expires')}
        errors={f.errors}
        optional
      />
      {residence && (
        <>
          <CheckCtl control={control} name="unlimited" label={t('form.unlimited')} />
          {!unlimited && (
            <DateCtl
              control={control}
              name="titleValidUntil"
              label={t('form.titleUntil')}
              errors={f.errors}
              optional
            />
          )}
          <TextCtl
            control={control}
            name="legalBasis"
            label={t('form.basis')}
            errors={f.errors}
            optional
            maxLength={80}
          />
        </>
      )}
      <div className={s.pair}>
        <TextCtl
          control={control}
          name="country"
          label={t('form.country')}
          errors={f.errors}
          optional
          maxLength={3}
          mono
        />
        <TextCtl
          control={control}
          name="numberTail"
          label={t('form.numberTail')}
          errors={f.errors}
          optional
          maxLength={4}
          mono
        />
      </div>
      <TextCtl
        control={control}
        name="notes"
        label={t('form.notes')}
        errors={f.errors}
        optional
        multiline
        maxLength={1000}
      />
    </FormDrawer>
  )
}

// ---- a trip ----

interface TripValues {
  holderId: string
  leftOn: string
  returnedOn: string
  stillAbroad: boolean
  destination: string
}

function tripValues(x: Trip | null, holderId: string): TripValues {
  return {
    holderId: x?.holderId ?? holderId,
    leftOn: x?.leftOn ?? '',
    returnedOn: x?.returnedOn ?? '',
    stillAbroad: false,
    destination: x?.destination ?? '',
  }
}

function tripInput(v: TripValues, today: string) {
  const choose = needsReturnChoice(v.leftOn, v.returnedOn || undefined, today)
  return {
    holderId: v.holderId,
    leftOn: v.leftOn,
    returnedOn: v.returnedOn,
    stillAbroad: choose && v.stillAbroad,
    destination: v.destination.trim(),
  }
}

// «＋ Поездка» and a trip's «Изменить»: whose, when they left and came back (or that they are still
// abroad, for a trip that began over two weeks ago), where to. Saving a calendar trip confirms it.
export function TripForm({
  open,
  trip,
  holders,
  today,
  onClose,
}: {
  open: boolean
  trip: Trip | null
  holders: readonly Holder[]
  today: string
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidatePermits()
  const add = useMutation(PermitsService.method.addPermitTrip)
  const save = useMutation(PermitsService.method.savePermitTrip)
  const first = holders.find((h) => h.isSelf)?.id ?? holders[0]?.id ?? ''
  const editing = trip !== null
  const addForm = useObligationForm({
    open: open && !editing,
    initial: () => tripValues(null, first),
    schema: AddPermitTripRequestSchema,
    toRequest: (v: TripValues): MessageInitShape<typeof AddPermitTripRequestSchema> => ({
      trip: tripInput(v, today),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'trip',
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [trip?.id],
    initial: () => tripValues(trip, first),
    schema: SavePermitTripRequestSchema,
    toRequest: (v: TripValues): MessageInitShape<typeof SavePermitTripRequestSchema> => ({
      id: trip?.id ?? '',
      trip: tripInput(v, today),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'trip',
  })
  const remove = useMutation(PermitsService.method.deletePermitTrip)
  const { confirm, dialog } = useConfirm()
  const f = editing ? editForm : addForm
  const { control, watch } = f.form
  const choose = needsReturnChoice(watch('leftOn'), watch('returnedOn') || undefined, today)
  const still = watch('stillAbroad')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('trips.title')}
      icon="calendar"
      title={editing ? t('form.editTrip') : t('form.newTrip')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={editing && trip?.status === 1 ? t('trips.confirm') : t('form.save')}
      error={f.error}
      testId="permits-trip-form"
      {...(trip
        ? {
            footerStart: (
              <>
                <Button
                  variant="ghost"
                  isDisabled={remove.isPending}
                  onPress={() =>
                    void confirm({
                      title: t('trips.confirmDelete', {
                        name: trip.destination || '—',
                        date: trip.leftOn,
                      }),
                      tone: 'danger',
                      confirmLabel: t('trips.delete'),
                      onConfirm: async () => {
                        await remove.mutateAsync({ id: trip.id })
                        await invalidate()
                        onClose()
                      },
                    })
                  }
                  data-testid="permits-trip-delete"
                >
                  {trip.source === TripSource.CALENDAR ? t('trips.dismiss') : t('trips.delete')}
                </Button>
                {dialog}
              </>
            ),
          }
        : {})}
    >
      {holders.length > 1 && (
        <SelectCtl
          control={control}
          name="holderId"
          label={t('trips.who')}
          errors={f.errors}
          options={holders.map((h) => ({ id: h.id, label: holderLabel(t, h) }))}
        />
      )}
      <TextCtl
        control={control}
        name="destination"
        label={t('trips.where')}
        errors={f.errors}
        optional
        maxLength={120}
        testId="permits-trip-where"
      />
      <div className={s.pair}>
        <DateCtl control={control} name="leftOn" label={t('trips.left')} errors={f.errors} />
        <DateCtl
          control={control}
          name="returnedOn"
          label={t('trips.back')}
          errors={f.errors}
          optional
        />
      </div>
      {choose && (
        <>
          <CheckCtl control={control} name="stillAbroad" label={t('trips.stillAbroad')} />
          {!still && <p className={s.muted}>{t('trips.needBack')}</p>}
        </>
      )}
    </FormDrawer>
  )
}

// ---- a person ----

interface HolderValues {
  name: string
  residentSince: string
  blueCardSince: string
  // 'none' for no German yet (REST's "").
  germanLevel: Exclude<(typeof LEVELS)[number], ''> | 'none'
  testPassedOn: string
  livelihoodOk: boolean
  rvMonthsManual: number
  rvManualThrough: string
}

function holderValues(h: Holder | null): HolderValues {
  const raw = h?.germanLevel ?? ''
  const level =
    raw && (LEVELS as readonly string[]).includes(raw)
      ? (raw as HolderValues['germanLevel'])
      : 'none'
  return {
    name: h?.name ?? '',
    residentSince: h?.residentSince ?? '',
    blueCardSince: h?.blueCardSince ?? '',
    germanLevel: level,
    testPassedOn: h?.testPassedOn ?? '',
    livelihoodOk: h?.livelihoodOk ?? false,
    rvMonthsManual: h?.rvMonthsManual ?? 0,
    rvManualThrough: h?.rvManualThrough ?? '',
  }
}

const holderInput = (v: HolderValues) => ({
  ...v,
  germanLevel: v.germanLevel === 'none' ? '' : v.germanLevel,
  name: v.name.trim(),
  rvMonthsManual: Number.isFinite(v.rvMonthsManual) ? v.rvMonthsManual : 0,
})

// «＋ Человек» and «Изменить данные»: a person's name and what the readiness estimates read —
// since when in Germany, the Blue Card, German level, the test, livelihood and the pension months.
export function HolderForm({
  open,
  holder,
  onClose,
}: {
  open: boolean
  holder: Holder | null
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidatePermits()
  const add = useMutation(PermitsService.method.addPermitHolder)
  const save = useMutation(PermitsService.method.savePermitHolder)
  const editing = holder !== null
  const addForm = useObligationForm({
    open: open && !editing,
    initial: () => holderValues(null),
    schema: AddPermitHolderRequestSchema,
    toRequest: (v: HolderValues): MessageInitShape<typeof AddPermitHolderRequestSchema> => ({
      holder: holderInput(v),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'holder',
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [holder?.id],
    initial: () => holderValues(holder),
    schema: SavePermitHolderRequestSchema,
    toRequest: (v: HolderValues): MessageInitShape<typeof SavePermitHolderRequestSchema> => ({
      id: holder?.id ?? '',
      holder: holderInput(v),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'holder',
  })
  const f = editing ? editForm : addForm
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('holder.details')}
      icon="user"
      title={editing ? t('form.editHolder') : t('form.newHolder')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('form.save')}
      error={f.error}
      testId="permits-holder-form"
    >
      <TextCtl
        control={control}
        name="name"
        label={t('holder.name')}
        errors={f.errors}
        maxLength={120}
        testId="permits-holder-name"
      />
      {editing && (
        <>
          <DateCtl
            control={control}
            name="residentSince"
            label={t('holder.residentSince')}
            errors={f.errors}
            optional
          />
          <DateCtl
            control={control}
            name="blueCardSince"
            label={t('holder.blueCardSince')}
            errors={f.errors}
            optional
          />
          <SelectCtl
            control={control}
            name="germanLevel"
            label={t('holder.level')}
            errors={f.errors}
            options={LEVELS.map((l) => ({
              id: l || 'none',
              label: l ? l.toUpperCase() : t('holder.levelNone'),
            }))}
          />
          <DateCtl
            control={control}
            name="testPassedOn"
            label={t('holder.test')}
            errors={f.errors}
            optional
          />
          <CheckCtl control={control} name="livelihoodOk" label={t('holder.livelihood')} />
          <Controller
            control={control}
            name="rvMonthsManual"
            render={({ field }) => (
              <NumberField
                label={t('holder.rvMonths')}
                value={field.value}
                minValue={0}
                maxValue={600}
                step={1}
                onChange={field.onChange}
              />
            )}
          />
          <DateCtl
            control={control}
            name="rvManualThrough"
            label={t('holder.rvThrough')}
            errors={f.errors}
            optional
            description={t('holder.rvHint')}
          />
        </>
      )}
    </FormDrawer>
  )
}
