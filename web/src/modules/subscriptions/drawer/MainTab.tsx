import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { listScope } from '../../../api/listScope.ts'
import { enumName } from '../../../api/restShape.ts'
import { DocumentService } from '../../../gen/lifeholder/documents/v1/documents_pb.ts'
import {
  DocumentRole,
  DocumentRoleSchema,
  EventKindSchema,
  EventSource,
  EventStatus,
  type GetSubscriptionResponse,
  SignalKind,
  SignalKindSchema,
  SubscriptionOrigin,
  SubscriptionStatus,
  TaxKind,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { DocLink } from '../../../ui/viewer/docLink.tsx'
import { MergeForm } from '../forms/MergeForm.tsx'
import type { T } from '../parts.tsx'
import {
  ContractService,
  cadenceName,
  categoryName,
  displayName,
  moneyOf,
  SubscriptionService,
  useInvalidateSubs,
} from '../queries.ts'
import { ContractPart } from './ContractPart.tsx'
import s from './drawer.module.css'
import { PromoPart } from './PromoPart.tsx'

// «Основное»: what to decide first (status, alerts, terms read from a contract), the facts, the
// contract and its Kündigung, a promo, what the caller's mail says, the documents, duplicates and
// the tax mark. Forms open in a FormDrawer; one-click decisions stay buttons here.
export function MainTab({
  t,
  d,
  onOpen,
}: {
  t: T
  d: GetSubscriptionResponse
  onOpen: (id: string) => void
}) {
  const x = d.subscription
  if (!x) return null
  return (
    <div className={s.tab} data-testid="subs-detail">
      {x.editable && <StatusActions t={t} d={d} />}
      <Alerts t={t} d={d} />
      <Facts t={t} d={d} />
      <ContractPart t={t} d={d} />
      <PromoPart t={t} s={x} />
      <MailSignals t={t} d={d} />
      <Documents t={t} d={d} />
      <Merge t={t} d={d} onOpen={onOpen} />
      <TaxMark t={t} d={d} />
    </div>
  )
}

function StatusActions({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const x = d.subscription
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const save = useMutation(SubscriptionService.method.updateSubscription, {
    onSettled: () => void invalidate(),
  })
  if (!x) return null
  const set = (status: SubscriptionStatus) => save.mutate({ id: x.id, status })
  const st = x.status
  return (
    <>
      <div className={s.actions} data-testid="subs-status-actions">
        {st === SubscriptionStatus.SUGGESTED && (
          <Button
            variant="pri"
            size="sm"
            data-testid="subs-act-confirm"
            isDisabled={save.isPending}
            onPress={() => set(SubscriptionStatus.ACTIVE)}
          >
            {t('act.confirm')}
          </Button>
        )}
        {(st === SubscriptionStatus.SUGGESTED || st === SubscriptionStatus.ACTIVE) && (
          <Button
            size="sm"
            data-testid="subs-act-cancelled"
            isDisabled={save.isPending}
            onPress={() => set(SubscriptionStatus.CANCELLED)}
          >
            {t('act.cancelled')}
          </Button>
        )}
        {st !== SubscriptionStatus.IGNORED && x.origin !== SubscriptionOrigin.MANUAL && (
          <Button
            size="sm"
            variant="ghost"
            data-testid="subs-act-ignore"
            isDisabled={save.isPending}
            onPress={() => set(SubscriptionStatus.IGNORED)}
          >
            {t('act.ignore')}
          </Button>
        )}
        {(st === SubscriptionStatus.IGNORED || st === SubscriptionStatus.CANCELLED) && (
          <Button
            size="sm"
            data-testid="subs-act-reactivate"
            isDisabled={save.isPending}
            onPress={() => set(SubscriptionStatus.ACTIVE)}
          >
            {t('act.reactivate')}
          </Button>
        )}
      </div>
      {save.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(save.error) })}
        </div>
      )}
    </>
  )
}

function Alerts({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateSubs()
  const dismiss = useMutation(SubscriptionService.method.dismissSubscriptionEvent, {
    onSettled: () => void invalidate(),
  })
  if (d.events.length === 0) return null
  const money = (m: { amount: string; currency: string } | undefined) =>
    m ? fmt.money(m.amount, m.currency) : '?'
  return (
    <section className={s.sec} aria-label={t('sec.alerts')} data-testid="subs-alerts-list">
      <h3 className={s.secTitle}>{t('sec.alerts')}</h3>
      <ul className={s.plainList}>
        {d.events.map((e) => (
          <li
            key={e.id}
            className={s.event}
            data-open={e.status === EventStatus.OPEN ? '' : undefined}
            data-testid="subs-event"
          >
            <span className={s.grow}>
              {t(`ev.${enumName(EventKindSchema, e.kind)}` as Parameters<T>[0], {
                date: fmt.date(e.on),
                old: money(e.oldAmount),
                new: money(e.newAmount),
              })}
              {e.source === EventSource.MAIL ? ` · ${t('ev.fromMail')}` : ''}
            </span>
            {e.status === EventStatus.OPEN && e.isMine ? (
              <Button
                size="sm"
                variant="ghost"
                data-testid="subs-event-dismiss"
                isDisabled={dismiss.isPending}
                onPress={() => dismiss.mutate({ id: e.id })}
              >
                {t('ev.dismiss')}
              </Button>
            ) : e.status !== EventStatus.OPEN ? (
              <span className={s.muted}>
                {t(e.status === EventStatus.RESOLVED ? 'ev.resolved' : 'ev.dismissed')}
              </span>
            ) : null}
          </li>
        ))}
      </ul>
    </section>
  )
}

function Facts({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const x = d.subscription
  const { fmt } = useLocale()
  if (!x) return null
  const a = moneyOf(x.amount, x.currency)
  const m = moneyOf(x.monthly, x.currency)
  const date = (v: string | undefined) => (v ? fmt.date(v) : '—')
  const cadence = cadenceName(x.cadence)
  const charged = `${fmt.money(a.amount, a.currency)} ${t(`per.${cadence}`)}`
  const facts: [string, string][] = [
    [
      t('dr.amount'),
      // A monthly charge is already its monthly value; the estimate only helps for another period.
      cadence === 'monthly'
        ? charged
        : `${charged} · ${t('dr.perMonth', { amount: fmt.money(m.amount, m.currency) })}`,
    ],
    [t('edit.category'), t(`cat.${categoryName(x.category)}`)],
    [t('dr.account'), x.accountName ?? '—'],
    [t('dr.owner'), x.ownerName.trim() || '—'],
    [t('dr.next'), date(x.nextCharge)],
    [t('dr.last'), date(x.lastCharge)],
    [t('dr.first'), date(x.firstCharge)],
  ]
  return (
    <section className={s.sec} aria-label={t('dr.facts')}>
      <dl className={s.kv}>
        {facts.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
        {x.notes && (
          <div>
            <dt>{t('edit.notes')}</dt>
            <dd className={s.pre}>{x.notes}</dd>
          </div>
        )}
      </dl>
    </section>
  )
}

function MailSignals({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const { fmt } = useLocale()
  const own = d.signals.filter((g) => g.isMine && g.kind !== SignalKind.RECEIPT)
  if (own.length === 0) return null
  return (
    <section className={s.sec} aria-label={t('sec.mail')} data-testid="subs-mail">
      <h3 className={s.secTitle}>
        {t('sec.mail')} <span className={s.muted}>· {t('sec.mailHint')}</span>
      </h3>
      <ul className={s.plainList}>
        {own.map((g) => (
          <li key={g.id} className={s.line}>
            <Chip>
              {t(`signals.kind.${enumName(SignalKindSchema, g.kind)}` as Parameters<T>[0])}
            </Chip>
            <span className={s.grow}>
              {g.subject}
              <span className={s.muted}>
                {' '}
                · {fmt.date(g.receivedOn)}
                {g.amount ? ` · ${fmt.money(g.amount)}` : ''}
                {g.effectiveOn
                  ? ` · ${t('signals.effective', { date: fmt.date(g.effectiveOn) })}`
                  : ''}
              </span>
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

function Documents({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const x = d.subscription
  const invalidate = useInvalidateSubs()
  const [query, setQuery] = useState('')
  const [submitted, setSubmitted] = useState('')
  const found = useQuery(
    DocumentService.method.listDocuments,
    { scope: listScope.all, q: submitted, pageSize: 8 },
    { enabled: submitted.length >= 2 },
  )
  const link = useMutation(ContractService.method.linkSubscriptionDocument, {
    onSuccess: () => {
      setSubmitted('')
      setQuery('')
    },
    onSettled: () => void invalidate(),
  })
  const unlink = useMutation(ContractService.method.unlinkSubscriptionDocument, {
    onSettled: () => void invalidate(),
  })
  if (!x) return null
  return (
    <section className={s.sec} aria-label={t('sec.docs')} data-testid="subs-docs">
      <h3 className={s.secTitle}>{t('sec.docs')}</h3>
      {d.documents.length === 0 ? (
        <p className={s.muted}>{t('docs.none')}</p>
      ) : (
        <ul className={s.plainList}>
          {d.documents.map((doc) => (
            <li key={doc.documentId} className={s.line}>
              <span className={s.grow}>
                <DocLink id={doc.documentId} testId="subs-doc-link">
                  {doc.title || doc.documentId}
                </DocLink>
                <span className={s.muted}>
                  {' '}
                  ·{' '}
                  {t(
                    `docs.role.${enumName(DocumentRoleSchema, doc.role) || 'other'}` as Parameters<T>[0],
                  )}
                  {doc.manual ? '' : ` · ${t('docs.auto')}`}
                </span>
              </span>
              {doc.isMine && (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={unlink.isPending}
                  onPress={() => unlink.mutate({ id: x.id, documentId: doc.documentId })}
                >
                  {t('docs.unlink')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      <form
        className={s.search}
        onSubmit={(e) => {
          e.preventDefault()
          setSubmitted(query.trim())
        }}
      >
        <input
          className="fld"
          type="search"
          placeholder={t('docs.search')}
          aria-label={t('docs.search')}
          value={query}
          data-testid="subs-doc-search"
          onChange={(e) => setQuery(e.target.value)}
        />
      </form>
      {submitted.length >= 2 &&
        (found.isPending ? (
          <p className={s.muted}>{t('docs.searching')}</p>
        ) : (found.data?.items ?? []).length === 0 ? (
          <p className={s.muted}>{t('docs.noResults')}</p>
        ) : (
          <ul className={s.plainList}>
            {(found.data?.items ?? []).map((doc) => (
              <li key={doc.id} className={s.line}>
                <span className={s.grow}>{doc.title}</span>
                <Button
                  size="sm"
                  data-testid="subs-doc-add"
                  isDisabled={link.isPending}
                  onPress={() =>
                    link.mutate({ id: x.id, documentId: doc.id, role: DocumentRole.CONTRACT })
                  }
                >
                  {t('docs.link')}
                </Button>
              </li>
            ))}
          </ul>
        ))}
    </section>
  )
}

// Duplicates: the subscriptions merged into this one («Разделить» splits one off again) and
// «Объединить с…» for one the detection did not recognise (a preview first, in a FormDrawer).
function Merge({
  t,
  d,
  onOpen,
}: {
  t: T
  d: GetSubscriptionResponse
  onOpen: (id: string) => void
}) {
  const x = d.subscription
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const [merging, setMerging] = useState(false)
  const split = useMutation(SubscriptionService.method.splitSubscription, {
    onSettled: () => void invalidate(),
  })
  if (!x) return null
  if (x.mergedInto) {
    return (
      <section className={s.sec} data-testid="subs-merged-into">
        <p className="notice">{t('merge.mergedInto')}</p>
        {x.editable && (
          <Button
            data-testid="subs-split-self"
            isDisabled={split.isPending}
            onPress={() => split.mutate({ id: x.id })}
          >
            {t('merge.split')}
          </Button>
        )}
      </section>
    )
  }
  if (!x.editable && d.merged.length === 0) return null
  return (
    <section className={s.sec} aria-label={t('sec.merged')} data-testid="subs-merge">
      {d.merged.length > 0 && (
        <>
          <h3 className={s.secTitle}>{t('sec.merged')}</h3>
          <p className={s.muted}>{t('merge.hint')}</p>
          <ul className={s.plainList} data-testid="subs-merged-list">
            {d.merged.map((m) => {
              const a = moneyOf(m.amount, m.currency)
              return (
                <li key={m.id} className={s.line} data-testid="subs-merged">
                  <span className={s.grow}>
                    {displayName(m)} · {fmt.money(a.amount, a.currency)}{' '}
                    {t(`per.${cadenceName(m.cadence)}`)}
                  </span>
                  {m.editable && (
                    <Button
                      size="sm"
                      variant="ghost"
                      data-testid="subs-split"
                      isDisabled={split.isPending}
                      onPress={() => split.mutate({ id: m.id })}
                    >
                      {t('merge.split')}
                    </Button>
                  )}
                </li>
              )
            })}
          </ul>
        </>
      )}
      {x.editable && (
        <Button
          size="sm"
          variant="ghost"
          data-testid="subs-merge-open"
          onPress={() => setMerging(true)}
        >
          {t('merge.open')}
        </Button>
      )}
      {split.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(split.error) })}
        </div>
      )}
      <MergeForm open={merging} s={x} onClose={() => setMerging(false)} onMerged={onOpen} />
    </section>
  )
}

function TaxMark({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const x = d.subscription
  if (!x) return null
  const kind =
    x.taxKind === TaxKind.VORSORGE
      ? 'vorsorge'
      : x.taxKind === TaxKind.WERBUNGSKOSTEN
        ? 'werbungskosten'
        : undefined
  const hint =
    !kind && x.taxHint && x.taxHint.kind !== TaxKind.UNSPECIFIED
      ? x.taxHint.kind === TaxKind.VORSORGE
        ? 'vorsorge'
        : 'werbungskosten'
      : undefined
  return (
    <section className={s.sec} aria-label={t('sec.tax')} data-testid="subs-tax">
      <h3 className={s.secTitle}>{t('sec.tax')}</h3>
      <p data-testid="subs-tax-value">
        {kind ? t(`tax.${kind}`) : t('tax.none')}
        {kind === 'werbungskosten' && x.workShare
          ? ` · ${t('tax.shareValue', { pct: Math.round(Number(x.workShare) * 100) })}`
          : ''}
      </p>
      {hint && <p className={s.muted}>{t('tax.hint', { kind: t(`tax.${hint}`) })}</p>}
      <p className={s.muted}>{t('tax.note')}</p>
    </section>
  )
}
