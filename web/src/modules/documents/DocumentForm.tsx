import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { svcKey } from '../../api/rpcKeys.ts'
import { applyViolations } from '../../api/violations.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Document,
  DocumentService,
  Source,
  UpdateDocumentRequestSchema,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { type T, useMembers } from './parts.tsx'

interface Values {
  title: string
  originalLocation: string
  shared: boolean
}

function valuesOf(doc: Document): Values {
  return {
    title: doc.title,
    originalLocation: doc.originalLocation ?? '',
    shared: doc.visibility === Visibility.HOUSEHOLD,
  }
}

// Only what changed goes out (UpdateDocumentRequest: an unset field stays as it is).
function toRequest(doc: Document, v: Values): MessageInitShape<typeof UpdateDocumentRequestSchema> {
  const before = valuesOf(doc)
  const title = v.title.trim()
  const place = v.originalLocation.trim()
  return {
    id: doc.id,
    ...(title !== before.title && title !== '' ? { title } : {}),
    ...(place !== before.originalLocation ? { originalLocation: place } : {}),
    ...(v.shared !== before.shared
      ? { visibility: v.shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE }
      : {}),
  }
}

function ruleText(t: T, type: string | undefined): string | undefined {
  if (!type || type === 'server') return undefined
  if (type.endsWith('max_len')) return t('edit.tooLong')
  return t('edit.invalid')
}

// «Изменить» of a document (papers/document-view.html, «Свойства»): its name, where the paper
// original is kept and whether the other members see it, in a FormDrawer checked by
// UpdateDocumentRequest's own rules. The owner's only: the server refuses anyone else.
export function DocumentForm({
  doc,
  open,
  onClose,
}: {
  doc: Document
  open: boolean
  onClose: () => void
}) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const qc = useQueryClient()
  const { others } = useMembers()
  const names = others(doc.ownerId)
    .map((o) => o.name)
    .join(', ')
  const spouse = names || undefined
  const update = useMutation(DocumentService.method.updateDocument)
  const form = useForm<Values>({
    defaultValues: valuesOf(doc),
    resolver: protoResolver(UpdateDocumentRequestSchema, (v: Values) => toRequest(doc, v)),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(valuesOf(doc))
  }, [open, doc.id])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    const req = toRequest(doc, v)
    if (Object.keys(req).length === 1) {
      onClose()
      return
    }
    try {
      await update.mutateAsync(req)
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
    }
  })
  const fromMail = doc.source === Source.GMAIL
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('edit.kind')}
      icon="doc"
      title={doc.label || doc.title}
      onSubmit={save}
      submitting={isSubmitting}
      submitLabel={t('edit.save')}
      testId="document-form"
      error={errors.root?.message ? t('edit.failed', { reason: errors.root.message }) : undefined}
    >
      <Controller
        control={form.control}
        name="title"
        render={({ field }) => (
          <TextField
            label={t('edit.title')}
            value={field.value}
            onChange={field.onChange}
            description={t('edit.titleHint')}
            errorMessage={ruleText(t, errors.title?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="originalLocation"
        render={({ field }) => (
          <TextField
            label={t('edit.place')}
            optional
            value={field.value}
            onChange={field.onChange}
            description={t('edit.placeHint')}
            errorMessage={ruleText(t, errors.originalLocation?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="shared"
        render={({ field }) => (
          <Switch
            isSelected={field.value}
            onChange={field.onChange}
            description={
              fromMail
                ? t('edit.sharedMail', { name: spouse ?? t('edit.spouse') })
                : t('edit.sharedHint', { name: spouse ?? t('edit.spouse') })
            }
          >
            {t('edit.shared')}
          </Switch>
        )}
      />
    </FormDrawer>
  )
}
