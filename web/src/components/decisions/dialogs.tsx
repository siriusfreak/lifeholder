import type { JsonObject, JsonValue } from '@bufbuild/protobuf'
import { type FormEvent, type ReactNode, useState } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Dialog } from '../../ui/kit/Dialog.tsx'
import { NumberField } from '../../ui/kit/NumberField.tsx'
import { RevertReport, type RevertSkip } from '../../ui/kit/RevertReport.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import s from './dialogs.module.css'
import { decisionMessages } from './i18n.ts'
import type { Decision, RevertReport as Report } from './queries.ts'

// The decision card's dialogs: a reason (reject, object, veto), a revert that shows its report,
// and the edit of a plan's params into a new plan of the person's own.

export type ReasonKind = 'reject' | 'object' | 'veto'

const NOTE_MAX = 500

export function ReasonDialog({
  kind,
  planTitle,
  onSubmit,
  onClose,
}: {
  kind: ReasonKind
  planTitle: string
  onSubmit: (note: string) => Promise<unknown>
  onClose: () => void
}) {
  const t = useT(decisionMessages)
  const errorText = useDescribeError()
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const title =
    kind === 'reject' ? t('reject.title') : kind === 'object' ? t('object.title') : t('veto.title')
  const confirm =
    kind === 'reject'
      ? t('reject.confirm')
      : kind === 'object'
        ? t('object.confirm')
        : t('veto.confirm')
  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await onSubmit(note.trim())
      onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={title}
      description={planTitle}
      isOpen
      onOpenChange={(open) => !open && onClose()}
      icon={<Icon name="x" />}
      tone={kind === 'reject' ? 'default' : 'danger'}
      footer={(close) => (
        <>
          <Button onPress={close}>{t('cancel')}</Button>
          <Button
            variant={kind === 'reject' ? 'pri' : 'danger'}
            isDisabled={busy}
            onPress={() => void submit()}
          >
            {confirm}
          </Button>
        </>
      )}
    >
      <form onSubmit={(e) => void submit(e)}>
        <TextField
          label={kind === 'object' ? t('object.reason') : t('reject.reason')}
          optional
          multiline
          rows={3}
          maxLength={NOTE_MAX}
          value={note}
          onChange={setNote}
          description={kind === 'object' ? t('object.hint') : t('reject.hint')}
          autoFocus
        />
      </form>
      {error !== null && (
        <p className={s.error} role="alert">
          {errorText(error)}
        </p>
      )}
    </Dialog>
  )
}

// The skipped refs (kind:id) as the person reads them: the label of that record in the plan's
// diff, else the ref itself.
export function reportSkips(report: Report, d?: Pick<Decision, 'diff'>): RevertSkip[] {
  return report.skipped.map((x) => {
    const row = d?.diff.find(
      (r) => `${r.entity}:${r.id}` === x.ref || r.ref?.id === x.ref.split(':')[1],
    )
    return { label: row?.label || x.ref, reason: x.reason }
  })
}

// «Откатить?» → the revert → its report in the same dialog.
export function RevertDialog({
  title,
  message,
  confirmLabel,
  decision,
  onRevert,
  onClose,
}: {
  title: string
  message: string
  confirmLabel: string
  decision?: Pick<Decision, 'diff'>
  onRevert: () => Promise<Report | undefined>
  onClose: () => void
}) {
  const t = useT(decisionMessages)
  const errorText = useDescribeError()
  const [report, setReport] = useState<Report | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const run = async () => {
    setBusy(true)
    setError(null)
    try {
      const r = await onRevert()
      setReport(r ?? null)
      if (!r) onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={report ? t('revert.done') : title}
      description={report ? undefined : message}
      isOpen
      onOpenChange={(open) => !open && onClose()}
      icon={<Icon name="undo" />}
      footer={(close) =>
        report ? (
          <Button variant="pri" onPress={close}>
            {t('close')}
          </Button>
        ) : (
          <>
            <Button onPress={close}>{t('cancel')}</Button>
            <Button variant="pri" isDisabled={busy} onPress={() => void run()}>
              {confirmLabel}
            </Button>
          </>
        )
      }
    >
      {report && (
        <RevertReport
          reverted={report.reverted}
          skipped={reportSkips(report, decision)}
          notUndone={report.notUndone}
        />
      )}
      {error !== null && (
        <p className={s.error} role="alert">
          {errorText(error)}
        </p>
      )}
    </Dialog>
  )
}

type JsonSchema = {
  type?: string | string[]
  enum?: readonly JsonValue[]
  format?: string
  title?: string
  properties?: Record<string, JsonSchema>
}

// One field of the edit form: a param, or a property of an object param (op.category).
interface Leaf {
  path: readonly string[]
  key: string
  schema: JsonSchema
  original: JsonValue | undefined
}

function scalar(v: JsonValue | undefined): v is string | number | boolean | null {
  return v === null || ['string', 'number', 'boolean'].includes(typeof v)
}

function isObject(v: JsonValue | undefined): v is JsonObject {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function typeOf(sc: JsonSchema, v: JsonValue | undefined): string {
  const t = Array.isArray(sc.type) ? sc.type.find((x) => x !== 'null') : sc.type
  if (t) return t
  if (Array.isArray(v)) return 'array'
  if (isObject(v)) return 'object'
  return typeof v === 'number' ? 'number' : typeof v === 'boolean' ? 'boolean' : 'string'
}

// The form's fields from the params and the kind's schema: an object param with known properties
// becomes its properties (op → kind, category, tax_tag), the rest one field each.
export function editLeaves(params: JsonObject, schema: JsonSchema | undefined): Leaf[] {
  const props = schema?.properties ?? {}
  const keys = [...new Set([...Object.keys(params), ...Object.keys(props)])].filter(
    (k) => k in params,
  )
  const out: Leaf[] = []
  for (const k of keys) {
    const sc = props[k] ?? {}
    const v = params[k]
    if (isObject(v) && sc.properties) {
      for (const sub of [...new Set([...Object.keys(sc.properties), ...Object.keys(v)])])
        out.push({ path: [k, sub], key: sub, schema: sc.properties[sub] ?? {}, original: v[sub] })
      continue
    }
    out.push({ path: [k], key: k, schema: sc, original: v })
  }
  return out
}

function getAt(o: JsonObject, path: readonly string[]): JsonValue | undefined {
  let cur: JsonValue | undefined = o
  for (const p of path) cur = isObject(cur) ? cur[p] : undefined
  return cur
}

function setAt(o: JsonObject, path: readonly string[], v: JsonValue | undefined): JsonObject {
  const [head, ...rest] = path
  if (head === undefined) return o
  const next: JsonObject = { ...o }
  if (rest.length === 0) {
    if (v === undefined || v === '') delete next[head]
    else next[head] = v
    return next
  }
  const inner = isObject(o[head]) ? (o[head] as JsonObject) : {}
  next[head] = setAt(inner, rest, v)
  return next
}

function show(v: JsonValue | undefined): string {
  if (v === undefined || v === null) return ''
  if (typeof v === 'string') return v
  return JSON.stringify(v, null, scalar(v) ? 0 : 2)
}

// Back from the text the person typed to the param's JSON type, or an error.
export function readParam(original: JsonValue | undefined, text: string): JsonValue | Error {
  if (typeof original === 'string' || original === undefined) return text
  if (typeof original === 'number') {
    const n = Number(text.replace(',', '.'))
    return Number.isFinite(n) ? n : new Error('number')
  }
  if (typeof original === 'boolean') return text.trim() === 'true'
  try {
    return JSON.parse(text) as JsonValue
  } catch {
    return new Error('json')
  }
}

// «Изменить план» (agents/plan-edit.html): the plan's params as typed fields from the kind's
// schema (a choice from its list, a number, a switch; a list of records is shown, not typed), the
// agent's value under each one, «Вернуть как было»; saving makes a new plan of the person's own
// (EditDecision) that the server previews and classes again. A shape the schema does not describe
// stays a JSON field.
export function EditDialog({
  planTitle,
  params,
  schema,
  fieldLabel = (k) => k,
  valueLabel = () => undefined,
  onSave,
  onClose,
}: {
  planTitle: string
  params: JsonObject
  schema?: JsonObject | undefined
  fieldLabel?: (key: string) => string
  valueLabel?: (field: string, value: string) => string | undefined
  onSave: (params: JsonObject) => Promise<unknown>
  onClose: () => void
}) {
  const t = useT(decisionMessages)
  const errorText = useDescribeError()
  const leaves = editLeaves(params, schema as JsonSchema | undefined)
  const [value, setValue] = useState<JsonObject>(params)
  const [texts, setTexts] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const id = (l: Leaf) => l.path.join('.')
  const bad = leaves.filter(
    (l) => texts[id(l)] !== undefined && readParam(l.original, texts[id(l)] ?? '') instanceof Error,
  )
  const save = async () => {
    if (bad.length > 0) return
    setBusy(true)
    setError(null)
    try {
      await onSave(value)
      onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const put = (l: Leaf, v: JsonValue | undefined) => setValue((x) => setAt(x, l.path, v))
  const label = (v: JsonValue | undefined, l: Leaf) =>
    typeof v === 'string' ? (valueLabel(l.key, v) ?? v) : show(v)
  return (
    <Dialog
      title={t('edit.title')}
      description={planTitle}
      isOpen
      onOpenChange={(open) => !open && onClose()}
      footer={(close) => (
        <>
          <Button onPress={close}>{t('cancel')}</Button>
          <Button
            variant="pri"
            isDisabled={busy || bad.length > 0 || leaves.length === 0}
            onPress={() => void save()}
          >
            {t('edit.save')}
          </Button>
        </>
      )}
    >
      <p className={s.intro}>{t('edit.intro')}</p>
      {leaves.length === 0 && <p className={s.intro}>{t('edit.none')}</p>}
      <div className={s.fields}>
        {leaves.map((l) => {
          const now = getAt(value, l.path)
          const changed = JSON.stringify(now) !== JSON.stringify(l.original)
          const name = fieldLabel(l.key)
          const agent = t('edit.agentValue', { value: label(l.original, l) || '—' })
          const kind = typeOf(l.schema, l.original)
          let input: ReactNode
          if (l.schema.enum && l.schema.enum.every((x) => typeof x === 'string')) {
            const opts = [
              ...new Set([
                ...(l.schema.enum as string[]),
                ...(typeof now === 'string' ? [now] : []),
              ]),
            ]
            input = (
              <Select
                label={name}
                description={agent}
                options={opts.map((o) => ({ id: o, label: valueLabel(l.key, o) ?? o }))}
                value={typeof now === 'string' ? now : null}
                onChange={(v) => put(l, v ?? undefined)}
              />
            )
          } else if (kind === 'boolean') {
            input = (
              <Switch isSelected={now === true} onChange={(v) => put(l, v)} description={agent}>
                {name}
              </Switch>
            )
          } else if (kind === 'integer' || kind === 'number') {
            input = (
              <NumberField
                label={name}
                description={agent}
                value={typeof now === 'number' ? now : Number.NaN}
                onChange={(v) => put(l, Number.isNaN(v) ? undefined : v)}
              />
            )
          } else if (kind === 'array' && Array.isArray(l.original) && l.original.every(scalar)) {
            // A list of records (the bookings' ids) is the plan's selection: shown, not typed.
            input = (
              <div className={s.readonly}>
                <span className={s.readonlyLabel}>{name}</span>
                <span>{t('edit.list', { n: Array.isArray(now) ? now.length : 0 })}</span>
              </div>
            )
          } else if (kind === 'string') {
            input = (
              <TextField
                label={name}
                description={agent}
                value={typeof now === 'string' ? now : show(now)}
                onChange={(v) => put(l, v)}
              />
            )
          } else {
            const text = texts[id(l)] ?? show(now)
            input = (
              <TextField
                label={t('edit.json', { field: name })}
                multiline
                mono
                rows={4}
                value={text}
                onChange={(v) => {
                  setTexts((x) => ({ ...x, [id(l)]: v }))
                  const parsed = readParam(l.original, v)
                  if (!(parsed instanceof Error)) put(l, parsed)
                }}
                errorMessage={bad.includes(l) ? t('edit.badJson') : undefined}
                description={agent}
              />
            )
          }
          return (
            <div key={id(l)} className={s.field} data-changed={changed ? '' : undefined}>
              {input}
              {changed && (
                <span className={s.reset}>
                  <Button
                    variant="link"
                    size="sm"
                    onPress={() => {
                      put(l, l.original)
                      setTexts((x) => {
                        const { [id(l)]: _, ...rest } = x
                        return rest
                      })
                    }}
                  >
                    {t('edit.reset')}
                  </Button>
                </span>
              )}
            </div>
          )
        })}
      </div>
      {error !== null && (
        <p className={s.error} role="alert">
          {errorText(error)}
        </p>
      )}
    </Dialog>
  )
}
