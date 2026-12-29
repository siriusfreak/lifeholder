import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { SelectCtl, TextCtl, useObligationForm } from '../../components/obligations/form.tsx'
import {
  AddEmergencyItemRequestSchema,
  UpdateEmergencyItemRequestSchema,
} from '../../gen/lifeholder/emergency/v1/emergency_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import s from './emergency.module.css'
import { messages } from './i18n.ts'
import { fieldLabel } from './parts.tsx'
import {
  EmergencyService,
  type Item,
  MANUAL_FIELDS,
  SECTIONS,
  Section,
  sectionName,
  useInvalidateEmergency,
} from './queries.ts'

type FieldKey = (typeof MANUAL_FIELDS)[number]

interface Values {
  section: Section
  title: string
  note: string
  location: string
  phone: string
  email: string
  address: string
  website: string
  provider: string
  reference: string
}

function valuesOf(it: Item | null): Values {
  const field = (k: FieldKey) => it?.fields.find((f) => f.key === k)?.value ?? ''
  return {
    section: it?.section ?? Section.CONTACTS,
    title: it?.title ?? '',
    note: it?.note ?? '',
    location: it?.location ?? '',
    phone: field('phone'),
    email: field('email'),
    address: field('address'),
    website: field('website'),
    provider: field('provider'),
    reference: field('reference'),
  }
}

const fieldsOf = (v: Values) =>
  MANUAL_FIELDS.filter((k) => v[k].trim() !== '').map((k) => ({ key: k, value: v[k].trim() }))

// «Вручную» (a person to call, an account without a feed, where the will is) and an entry's
// «Изменить»: the note for the spouse and where the original lies; an entry made by hand also its
// section, name and contact fields. Never passwords, PINs or TANs: the server refuses what looks
// like one (secret_like).
export function ItemForm({
  open,
  item,
  onClose,
}: {
  open: boolean
  // null: a new entry by hand.
  item: Item | null
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateEmergency()
  const add = useMutation(EmergencyService.method.addEmergencyItem)
  const update = useMutation(EmergencyService.method.updateEmergencyItem)
  const editing = item !== null
  const manual = !item || item.manual
  const addForm = useObligationForm({
    open: open && !editing,
    initial: () => valuesOf(null),
    schema: AddEmergencyItemRequestSchema,
    toRequest: (v: Values): MessageInitShape<typeof AddEmergencyItemRequestSchema> => ({
      manual: { section: v.section, title: v.title.trim(), fields: fieldsOf(v) },
      note: v.note.trim(),
      location: v.location.trim(),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    strip: 'manual',
    errors: messages,
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [item?.id],
    initial: () => valuesOf(item),
    schema: UpdateEmergencyItemRequestSchema,
    toRequest: (v: Values): MessageInitShape<typeof UpdateEmergencyItemRequestSchema> => ({
      id: item?.id ?? '',
      note: v.note.trim(),
      location: v.location.trim(),
      ...(item?.manual
        ? { title: v.title.trim(), section: v.section, fields: { items: fieldsOf(v) } }
        : {}),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: messages,
  })
  const f = editing ? editForm : addForm
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="shield"
      title={editing ? (item?.title ?? '') : t('manual.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={editing ? t('form.save') : t('manual.add')}
      error={f.error}
      testId="emergency-form"
    >
      {manual && (
        <>
          <SelectCtl
            control={control}
            name="section"
            label={t('manual.section')}
            errors={f.errors}
            options={SECTIONS.map((x) => ({ id: x, label: t(`section.${sectionName(x)}`) }))}
          />
          <TextCtl
            control={control}
            name="title"
            label={t('form.title')}
            errors={f.errors}
            maxLength={200}
            testId="emergency-manual-title"
          />
          {MANUAL_FIELDS.map((k) => (
            <TextCtl
              key={k}
              control={control}
              name={k}
              label={fieldLabel(t, k)}
              errors={f.errors}
              optional
              maxLength={300}
              testId={`emergency-manual-${k}`}
            />
          ))}
        </>
      )}
      <TextCtl
        control={control}
        name="location"
        label={t('items.location')}
        errors={f.errors}
        optional
        maxLength={300}
        testId="emergency-location"
      />
      <TextCtl
        control={control}
        name="note"
        label={t('items.note')}
        errors={f.errors}
        optional
        multiline
        maxLength={2000}
        testId="emergency-note"
      />
      <p className={s.muted}>{t('nopw')}</p>
    </FormDrawer>
  )
}
