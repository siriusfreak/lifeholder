import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { svcKey } from '../../api/rpcKeys.ts'
import { applyViolations } from '../../api/violations.ts'
import {
  type Candidate,
  CreateShareBundleRequestSchema,
  Lang,
  Purpose,
  ShareService,
  type SummaryKind,
  type SummaryOption,
} from '../../gen/lifeholder/share/v1/share_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox, Switch } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import s from './share.module.css'
import {
  DAY_CHOICES,
  DEFAULT_DAYS,
  DOC_TYPES,
  isDocType,
  LANGS,
  type PickedDoc,
  PURPOSES,
  purposeName,
  summaryId,
} from './view.ts'

type T = TFunction<MessageKey<typeof messages>>

interface Values {
  purpose: Purpose
  recipient: string
  title: string
  lang: Lang
  days: number
  pin: string
  watermark: boolean
  note: string
}

const initial: Values = {
  purpose: Purpose.FLAT_APPLICATION,
  recipient: '',
  title: '',
  lang: Lang.DE,
  days: DEFAULT_DAYS,
  pin: '',
  watermark: true,
  note: '',
}

function ruleText(t: T, type: string | undefined): string | undefined {
  if (!type || type === 'server') return undefined
  if (type.endsWith('min_len') || type === 'required') return t('form.required')
  if (type.endsWith('max_len')) return t('form.tooLong')
  return t('form.invalid')
}

// «Поделиться…» (§9.45): a read-only link for one outside party, made from a document's page, the
// documents' selection, the Notfallordner or the links page. The documents and summaries it was
// opened with are picked already; more come from the search. A document from the caller's mail goes
// out only after its own consent; one from the spouse's mail never does. The link is shown once.
export default function ShareDrawer({
  open,
  onClose,
  documents = [],
  summaryKind,
}: {
  open: boolean
  onClose: () => void
  documents?: readonly PickedDoc[]
  // Pick the first summary of this kind once they load (the Notfallordner's binder).
  summaryKind?: SummaryKind
}) {
  const t = useT(messages)
  const errorText = useDescribeError(messages)
  const qc = useQueryClient()
  const [docs, setDocs] = useState<string[]>([])
  const [known, setKnown] = useState<Map<string, PickedDoc>>(new Map())
  const [sums, setSums] = useState<string[]>([])
  const [confirming, setConfirming] = useState<PickedDoc[] | null>(null)
  const [created, setCreated] = useState<{ url: string; pin: boolean } | null>(null)
  const summaries = useQuery(ShareService.method.listShareSummaries, {}, { enabled: open })
  const create = useMutation(ShareService.method.createShareBundle)

  const toRequest = (
    v: Values,
    confirm: readonly string[] = [],
  ): MessageInitShape<typeof CreateShareBundleRequestSchema> => ({
    recipient: v.recipient.trim(),
    purpose: v.purpose,
    lang: v.lang,
    days: v.days,
    watermark: v.watermark,
    documents: docs,
    confirmMail: [...confirm],
    summaries: sums.flatMap((id) => {
      const o = summaries.data?.items.find((x) => summaryId(x) === id)
      return o ? [{ kind: o.kind, key: o.key }] : []
    }),
    ...(v.title.trim() ? { title: v.title.trim() } : {}),
    ...(v.note.trim() ? { note: v.note.trim() } : {}),
    ...(v.pin ? { pin: v.pin } : {}),
  })
  const form = useForm<Values>({
    defaultValues: initial,
    resolver: protoResolver(CreateShareBundleRequestSchema, (v: Values) => toRequest(v)),
  })

  // A fresh form, with what it was opened for, each time it opens.
  // biome-ignore lint/correctness/useExhaustiveDependencies: only on opening.
  useEffect(() => {
    if (!open) return
    form.reset(initial)
    const allowed = documents.filter((d) => !d.foreign)
    setDocs(allowed.map((d) => d.id))
    setKnown(new Map(documents.map((d) => [d.id, d])))
    setSums([])
    setConfirming(null)
    setCreated(null)
    create.reset()
  }, [open])
  // The summary it was opened for, once the options are known.
  useEffect(() => {
    if (!open || summaryKind === undefined || !summaries.data) return
    const first = summaries.data.items.find((o) => o.kind === summaryKind)
    if (first) setSums((xs) => (xs.length === 0 ? [summaryId(first)] : xs))
  }, [open, summaryKind, summaries.data])

  const { errors, isSubmitting } = form.formState
  const send = async (v: Values, confirm: readonly string[]) => {
    try {
      const r = await create.mutateAsync(toRequest(v, confirm))
      setCreated({ url: r.url, pin: v.pin !== '' })
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void qc.invalidateQueries({ queryKey: svcKey(ShareService) })
    }
  }
  const submit = form.handleSubmit(async (v) => {
    if (docs.length + sums.length === 0) {
      form.setError('root', { type: 'server', message: t('new.needOne') })
      return
    }
    const mail = docs.map((id) => known.get(id)).filter((d): d is PickedDoc => !!d?.fromMail)
    if (mail.length > 0) {
      setConfirming(mail)
      return
    }
    await send(v, [])
  })
  const foreign = documents.filter((d) => d.foreign)

  if (created) {
    return (
      <FormDrawer
        open={open}
        onClose={onClose}
        kind={t('drawer.kind')}
        icon="link"
        title={t('created.title')}
        onSubmit={onClose}
        submitLabel={t('created.done')}
        testId="share-created"
      >
        <CreatedLink t={t} url={created.url} pin={created.pin} />
      </FormDrawer>
    )
  }

  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="link"
      title={t('drawer.title')}
      onSubmit={submit}
      submitting={isSubmitting || create.isPending || confirming !== null}
      submitLabel={t('new.create')}
      testId="share-new"
      error={errors.root?.message ? t('failed', { reason: errors.root.message }) : undefined}
    >
      <p className={s.lead}>{t('page.lead')}</p>
      <Controller
        control={form.control}
        name="purpose"
        render={({ field }) => (
          <Select
            label={t('new.purpose')}
            value={field.value}
            onChange={(v) => {
              if (v === null) return
              field.onChange(v)
            }}
            options={PURPOSES.map((p) => ({ id: p, label: t(`purpose.${purposeName(p)}`) }))}
          />
        )}
      />
      <Controller
        control={form.control}
        name="recipient"
        render={({ field }) => (
          <TextField
            label={t('new.recipient')}
            placeholder={t('new.recipientHint')}
            value={field.value}
            onChange={field.onChange}
            maxLength={120}
            errorMessage={ruleText(t, errors.recipient?.type)}
          />
        )}
      />
      <DocsPicker
        t={t}
        docs={docs}
        known={known}
        onToggle={(c) => {
          setKnown((m) => new Map(m).set(c.id, c))
          setDocs((d) => (d.includes(c.id) ? d.filter((x) => x !== c.id) : [...d, c.id]))
        }}
      />
      {foreign.length > 0 && (
        <p className={s.warn} data-testid="share-foreign">
          {t('new.foreignLeft', { n: foreign.length })}
        </p>
      )}
      <Summaries
        t={t}
        options={summaries.data?.items ?? []}
        picked={sums}
        onToggle={(id) =>
          setSums((xs) => (xs.includes(id) ? xs.filter((x) => x !== id) : [...xs, id]))
        }
      />
      <p className={s.count} data-testid="share-selected">
        {t('new.selected', { n: docs.length + sums.length })}
      </p>
      <div className={s.pair}>
        <Controller
          control={form.control}
          name="days"
          render={({ field }) => (
            <Select
              label={t('new.days')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={DAY_CHOICES.map((n) => ({ id: n, label: t('new.daysN', { n }) }))}
            />
          )}
        />
        <Controller
          control={form.control}
          name="lang"
          render={({ field }) => (
            <Select
              label={t('new.lang')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={LANGS}
            />
          )}
        />
      </div>
      <Controller
        control={form.control}
        name="pin"
        render={({ field }) => (
          <TextField
            label={t('new.pin')}
            optional
            type="password"
            autoComplete="new-password"
            value={field.value}
            onChange={field.onChange}
            maxLength={32}
            description={t('new.pinHint')}
            errorMessage={ruleText(t, errors.pin?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="watermark"
        render={({ field }) => (
          <Switch isSelected={field.value} onChange={field.onChange}>
            {t('new.watermark')}
          </Switch>
        )}
      />
      <Controller
        control={form.control}
        name="title"
        render={({ field }) => (
          <TextField
            label={t('new.title2')}
            optional
            placeholder={t('new.titleHint')}
            value={field.value}
            onChange={field.onChange}
            maxLength={120}
          />
        )}
      />
      <Controller
        control={form.control}
        name="note"
        render={({ field }) => (
          <TextField
            label={t('new.note')}
            optional
            multiline
            rows={2}
            value={field.value}
            onChange={field.onChange}
            maxLength={1000}
          />
        )}
      />
      {confirming && (
        <div
          className={s.confirm}
          role="alertdialog"
          aria-label={t('mail.title')}
          data-testid="share-mail-confirm"
        >
          <strong>{t('mail.title')}</strong>
          <span>{t('mail.text')}</span>
          <ul>
            {confirming.map((c) => (
              <li key={c.id}>{c.title}</li>
            ))}
          </ul>
          <div className={s.actions}>
            <Button
              variant="pri"
              size="sm"
              onPress={() => {
                const ids = confirming.map((c) => c.id)
                setConfirming(null)
                void send(form.getValues(), ids)
              }}
              data-testid="share-mail-yes"
            >
              {t('mail.confirm')}
            </Button>
            <Button variant="ghost" size="sm" onPress={() => setConfirming(null)}>
              {t('mail.cancel')}
            </Button>
          </div>
        </div>
      )}
    </FormDrawer>
  )
}

// The documents of the link: those picked and a search over what the caller may hand out.
function DocsPicker({
  t,
  docs,
  known,
  onToggle,
}: {
  t: T
  docs: readonly string[]
  known: ReadonlyMap<string, PickedDoc>
  onToggle: (c: PickedDoc) => void
}) {
  const { fmt } = useLocale()
  const id = useId()
  const [q, setQ] = useState('')
  const [docType, setDocType] = useState('')
  const [taxYear, setTaxYear] = useState(0)
  const years = Array.from({ length: 6 }, (_, i) => new Date().getFullYear() - i)
  const cands = useQuery(ShareService.method.listShareCandidates, {
    q: q.trim(),
    docType,
    ...(taxYear ? { taxYear } : {}),
  })
  const picked = docs.map((d) => known.get(d)).filter((d): d is PickedDoc => !!d)
  const shown = useMemo(
    () => (cands.data?.items ?? []).filter((c) => !docs.includes(c.id)),
    [cands.data, docs],
  )
  const pick = (c: Candidate): PickedDoc => ({
    id: c.id,
    title: c.title,
    fromMail: c.fromMail && c.mine,
    foreign: !c.allowed,
  })
  const line = (c: Candidate) =>
    [
      isDocType(c.docType) ? t(`type.${c.docType}`) : '',
      c.issuer,
      c.date ? fmt.date(c.date) : '',
      c.mine ? t('new.mine') : t('new.partner'),
      c.fromMail ? (c.allowed ? t('new.mail') : t('new.mailForeign')) : '',
    ]
      .filter(Boolean)
      .join(' · ')
  return (
    <fieldset className={s.docs} aria-labelledby={`${id}-h`}>
      <legend id={`${id}-h`} className={s.legend}>
        {t('new.docs')}
      </legend>
      {picked.length > 0 && (
        <ul className={s.list} data-testid="share-picked">
          {picked.map((d) => (
            <li key={d.id}>
              <Checkbox isSelected onChange={() => onToggle(d)}>
                <span className={s.name}>
                  {d.title}
                  {d.fromMail && <span className={s.sub}>{t('new.mail')}</span>}
                </span>
              </Checkbox>
            </li>
          ))}
        </ul>
      )}
      <div className={s.filters}>
        <TextField
          label={t('new.search')}
          type="search"
          value={q}
          onChange={setQ}
          maxLength={200}
        />
        <Select
          label={t('new.docType')}
          value={docType}
          onChange={(v) => setDocType(v ?? '')}
          options={[
            { id: '', label: t('new.anyType') },
            ...DOC_TYPES.map((d) => ({ id: d, label: t(`type.${d}`) })),
          ]}
        />
        <Select
          label={t('new.taxYear')}
          value={taxYear}
          onChange={(v) => setTaxYear(v ?? 0)}
          options={[
            { id: 0, label: t('new.anyYear') },
            ...years.map((y) => ({ id: y, label: String(y) })),
          ]}
        />
      </div>
      {cands.isPending ? (
        <p className={s.sub}>{t('loading')}</p>
      ) : shown.length === 0 ? (
        <p className={s.sub}>{t('new.noDocs')}</p>
      ) : (
        <ul className={s.list} data-testid="share-candidates">
          {shown.slice(0, 30).map((c) => (
            <li key={c.id} data-testid={`share-cand-${c.id}`}>
              <Checkbox
                isSelected={false}
                isDisabled={!c.allowed}
                onChange={() => onToggle(pick(c))}
              >
                <span className={s.name}>
                  {c.title}
                  <span className={s.sub}>{line(c)}</span>
                </span>
              </Checkbox>
            </li>
          ))}
        </ul>
      )}
    </fieldset>
  )
}

function Summaries({
  t,
  options,
  picked,
  onToggle,
}: {
  t: T
  options: readonly SummaryOption[]
  picked: readonly string[]
  onToggle: (id: string) => void
}) {
  return (
    <fieldset className={s.docs}>
      <legend className={s.legend}>{t('new.summaries')}</legend>
      {options.length === 0 ? (
        <p className={s.sub}>{t('new.noSummaries')}</p>
      ) : (
        <ul className={s.list}>
          {options.map((o) => (
            <li key={summaryId(o)}>
              <Checkbox
                isSelected={picked.includes(summaryId(o))}
                onChange={() => onToggle(summaryId(o))}
              >
                {o.label}
              </Checkbox>
            </li>
          ))}
        </ul>
      )}
    </fieldset>
  )
}

// The link, shown once: copy it now; only its fingerprint is kept.
function CreatedLink({ t, url, pin }: { t: T; url: string; pin: boolean }) {
  const [copied, setCopied] = useState(false)
  return (
    <div className={s.created}>
      <p className={s.sub}>{t('created.once')}</p>
      <TextField label={t('created.title')} value={url} isReadOnly mono />
      <div className={s.actions}>
        {typeof navigator !== 'undefined' && navigator.clipboard && (
          <Button
            size="sm"
            onPress={() => {
              void navigator.clipboard.writeText(url).then(() => setCopied(true))
            }}
          >
            {copied ? t('created.copied') : t('created.copy')}
          </Button>
        )}
      </div>
      {pin && <p className={s.warn}>{t('created.pin')}</p>}
    </div>
  )
}
