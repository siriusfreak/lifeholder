import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  CheckCtl,
  DateCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../../components/obligations/form.tsx'
import {
  AddHealthEntryRequestSchema,
  SaveHealthProfileRequestSchema,
  UpdateHealthEntryRequestSchema,
} from '../../../gen/lifeholder/health/v1/health_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { FormDrawer } from '../../../ui/kit/FormDrawer.tsx'
import { NumberField } from '../../../ui/kit/NumberField.tsx'
import s from './health.module.css'
import { messages } from './i18n.ts'
import {
  type Entry,
  HealthService,
  KINDS,
  Kind,
  kindName,
  type Overview,
  todayIso,
  useInvalidateHealth,
} from './queries.ts'

interface EntryValues {
  kind: Kind
  doneOn: string
  title: string
}

// «＋ Мероприятие» and an activity's «Изменить»: what (dentist, check-up, a course…), when and a
// note. Saving a calendar proposal confirms it.
export function EntryForm({
  open,
  entry,
  year,
  onClose,
}: {
  open: boolean
  entry: Entry | null
  year: number
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateHealth()
  const add = useMutation(HealthService.method.addHealthEntry)
  const update = useMutation(HealthService.method.updateHealthEntry)
  const editing = entry !== null
  const day = year === new Date().getFullYear() ? todayIso() : `${year}-06-30`
  const addForm = useObligationForm({
    open: open && !editing,
    deps: [year],
    initial: (): EntryValues => ({ kind: Kind.DENTIST, doneOn: day, title: '' }),
    schema: AddHealthEntryRequestSchema,
    toRequest: (v: EntryValues): MessageInitShape<typeof AddHealthEntryRequestSchema> => ({
      kind: v.kind,
      doneOn: v.doneOn,
      ...(v.title.trim() ? { title: v.title.trim() } : {}),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [entry?.id],
    initial: (): EntryValues => ({
      kind: entry?.kind ?? Kind.DENTIST,
      doneOn: entry?.doneOn ?? day,
      title: entry?.title ?? '',
    }),
    schema: UpdateHealthEntryRequestSchema,
    toRequest: (v: EntryValues): MessageInitShape<typeof UpdateHealthEntryRequestSchema> => ({
      id: entry?.id ?? '',
      kind: v.kind,
      doneOn: v.doneOn,
      title: v.title.trim(),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const f = editing ? editForm : addForm
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="heart"
      title={editing ? t('form.editEntry') : t('form.newEntry')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={editing ? t('form.save') : t('bonus.save')}
      error={f.error}
      testId="health-entry-form"
    >
      <SelectCtl
        control={control}
        name="kind"
        label={t('bonus.kind')}
        errors={f.errors}
        options={KINDS.map((k) => ({ id: k, label: t(`kind.${kindName(k)}`) }))}
      />
      <DateCtl control={control} name="doneOn" label={t('bonus.date')} errors={f.errors} />
      <TextCtl
        control={control}
        name="title"
        label={t('bonus.note')}
        errors={f.errors}
        optional
        maxLength={200}
        testId="health-add-title"
      />
    </FormDrawer>
  )
}

interface ProfileValues {
  insurerName: string
  insurerIban: string
  memberNo: string
  watchZusatz: boolean
  bonusProgramme: boolean
  bonusDeadlineDay: number
  bonusDeadlineMonth: number
  bonusheft: boolean
}

// «Настройки»: the Krankenkasse (its name finds the bonus payout), its IBAN and the member number
// (optional), what to watch, and the bonus programme's hand-in day.
export function ProfileForm({
  open,
  o,
  onClose,
}: {
  open: boolean
  o: Overview | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateHealth()
  const save = useMutation(HealthService.method.saveHealthProfile)
  const p = o?.profile
  const f = useObligationForm({
    open,
    initial: (): ProfileValues => ({
      insurerName: p?.insurerName ?? '',
      insurerIban: p?.insurerIban ?? '',
      memberNo: p?.memberNo ?? '',
      watchZusatz: p?.watchZusatz ?? true,
      bonusProgramme: p?.bonusProgramme ?? false,
      bonusDeadlineDay: p?.bonusDeadlineDay || 31,
      bonusDeadlineMonth: p?.bonusDeadlineMonth || 3,
      bonusheft: p?.bonusheft ?? false,
    }),
    schema: SaveHealthProfileRequestSchema,
    toRequest: (v: ProfileValues): MessageInitShape<typeof SaveHealthProfileRequestSchema> => ({
      ...v,
      insurerName: v.insurerName.trim(),
      insurerIban: v.insurerIban.replace(/\s/g, ''),
      memberNo: v.memberNo.trim(),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('settings.title')}
      icon="heart"
      title={t('settings.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('settings.save')}
      error={f.error}
      testId="health-settings"
    >
      <TextCtl
        control={control}
        name="insurerName"
        label={t('settings.insurer')}
        description={t('settings.insurerHint')}
        errors={f.errors}
        maxLength={120}
        testId="health-insurer"
      />
      <TextCtl
        control={control}
        name="insurerIban"
        label={t('settings.iban')}
        errors={f.errors}
        maxLength={42}
        mono
      />
      <TextCtl
        control={control}
        name="memberNo"
        label={t('settings.memberNo')}
        description={t('settings.memberNoHint')}
        errors={f.errors}
        maxLength={20}
        mono
        testId="health-member-no"
      />
      <CheckCtl control={control} name="watchZusatz" label={t('settings.watch')} />
      <CheckCtl control={control} name="bonusProgramme" label={t('settings.bonus')} />
      <fieldset className={s.fieldset}>
        <legend className={s.legend}>{t('settings.deadline')}</legend>
        <div className={s.pair}>
          <Controller
            control={control}
            name="bonusDeadlineDay"
            render={({ field }) => (
              <NumberField
                label={t('settings.day')}
                value={field.value}
                minValue={1}
                maxValue={31}
                step={1}
                onChange={field.onChange}
              />
            )}
          />
          <Controller
            control={control}
            name="bonusDeadlineMonth"
            render={({ field }) => (
              <NumberField
                label={t('settings.month')}
                value={field.value}
                minValue={1}
                maxValue={12}
                step={1}
                onChange={field.onChange}
              />
            )}
          />
        </div>
      </fieldset>
      <CheckCtl control={control} name="bonusheft" label={t('settings.heft')} />
    </FormDrawer>
  )
}
