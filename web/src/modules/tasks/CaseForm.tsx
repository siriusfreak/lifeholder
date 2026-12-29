import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useRef } from 'react'
import {
  CheckCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  type CaseDetail,
  CreateCaseRequestSchema,
  UpdateCaseRequestSchema,
} from '../../gen/lifeholder/cases/v1/cases_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import {
  CasesService,
  KINDS,
  type Kind,
  kindName,
  STATUSES,
  type Status,
  statusName,
  useInvalidateCases,
} from './cases.ts'
import { messages } from './i18n.ts'
import s from './tasks.module.css'

interface Values {
  title: string
  kind: Kind
  status: Status
  reference: string
  notes: string
  shared: boolean
}

function valuesOf(c: CaseDetail | null): Values {
  return {
    title: c?.title ?? '',
    kind: c?.kind ?? KINDS[0] ?? (1 as Kind),
    status: c?.status ?? STATUSES[0] ?? (1 as Status),
    reference: c?.reference ?? '',
    notes: c?.notes ?? '',
    shared: c ? c.visibility === Visibility.HOUSEHOLD : true,
  }
}

function newRequest(v: Values): MessageInitShape<typeof CreateCaseRequestSchema> {
  return {
    title: v.title.trim(),
    kind: v.kind,
    status: v.status,
    ...(v.reference.trim() ? { reference: v.reference.trim() } : {}),
    ...(v.notes.trim() ? { notes: v.notes.trim() } : {}),
    visibility: v.shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
  }
}

function editRequest(c: CaseDetail, v: Values): MessageInitShape<typeof UpdateCaseRequestSchema> {
  const out: MessageInitShape<typeof UpdateCaseRequestSchema> = { id: c.id }
  const title = v.title.trim()
  if (title !== c.title) out.title = title
  if (v.kind !== c.kind) out.kind = v.kind
  if (v.status !== c.status) out.status = v.status
  if (v.reference.trim() !== c.reference) out.reference = v.reference.trim()
  if (v.notes.trim() !== c.notes) out.notes = v.notes.trim()
  return out
}

// «＋ Дело» and «Изменить» of a case: its name, topic, status, Aktenzeichen and notes, and for a new
// one whether the spouse sees it (a case's sharing changes later from its drawer). Checked by the
// request's own rules.
export function CaseForm({
  open,
  c,
  onClose,
  onCreated,
}: {
  open: boolean
  c: CaseDetail | null
  onClose: () => void
  onCreated?: (id: string) => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateCases()
  const create = useMutation(CasesService.method.createCase)
  const update = useMutation(CasesService.method.updateCase)
  const kinds = KINDS.map((k) => ({ id: k, label: t(`topic.${kindName(k)}`) }))
  const statuses = STATUSES.map((x) => ({ id: x, label: t(`status.${statusName(x)}`) }))
  const editing = c !== null
  // The new case opens in its drawer instead of the form just closing (one change of the URL: two
  // in a row would lose the first).
  const created = useRef<string | null>(null)
  const createForm = useObligationForm({
    open: open && !editing,
    initial: () => valuesOf(null),
    schema: CreateCaseRequestSchema,
    toRequest: newRequest,
    send: async (req) => {
      const res = await create.mutateAsync(req)
      await invalidate()
      created.current = res.case?.id ?? null
    },
    onDone: () => {
      const id = created.current
      created.current = null
      if (id && onCreated) onCreated(id)
      else onClose()
    },
  })
  const editForm = useObligationForm({
    open: open && editing,
    deps: [c?.id, c?.updatedAt?.seconds],
    initial: () => valuesOf(c),
    schema: UpdateCaseRequestSchema,
    toRequest: (v: Values) => (c ? editRequest(c, v) : { id: '' }),
    send: async (req) => {
      if (Object.keys(req).length > 1) await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const f = editing ? editForm : createForm
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('case.kind')}
      icon="folder"
      title={editing ? t('caseForm.edit') : t('caseForm.new')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={editing ? t('caseForm.save') : t('caseForm.create')}
      error={f.error}
      testId="case-form"
    >
      <TextCtl
        control={control}
        name="title"
        label={t('caseForm.title')}
        description={t('caseForm.titleHint')}
        errors={f.errors}
        maxLength={200}
        testId="case-form-title"
      />
      <SelectCtl
        control={control}
        name="kind"
        label={t('caseForm.topic')}
        errors={f.errors}
        options={kinds}
      />
      <SelectCtl
        control={control}
        name="status"
        label={t('caseForm.status')}
        errors={f.errors}
        options={statuses}
      />
      <TextCtl
        control={control}
        name="reference"
        label={t('caseForm.reference')}
        errors={f.errors}
        optional
        maxLength={100}
        mono
      />
      <TextCtl
        control={control}
        name="notes"
        label={t('caseForm.notes')}
        errors={f.errors}
        optional
        multiline
        maxLength={4000}
      />
      {!editing && <CheckCtl control={control} name="shared" label={t('caseForm.shared')} />}
      {!editing && <p className={s.muted}>{t('caseForm.sharedHint')}</p>}
    </FormDrawer>
  )
}
