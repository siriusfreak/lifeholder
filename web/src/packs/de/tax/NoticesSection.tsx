import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import type { TaxPerson } from '../../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  NoticeService,
  type TaxNotice,
  TaxNoticeKind,
  type TaxNoticePayment,
  TaxNoticePaymentKind,
  TaxNoticePaymentStatus,
} from '../../../gen/lifeholder/taxbescheid/v1/taxbescheid_pb.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import {
  amt,
  EvidenceLink,
  num,
  type TaxSlotProps,
  taxPath,
  useInvalidateTax,
} from '../../../modules/tax/packApi.ts'
import { Icon } from '../../../ui/icons.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { DocLink } from '../../../ui/viewer/docLink.tsx'
import { bescheidMessages } from './i18nBescheid.ts'
import css from './tax.module.css'

type BT = TFunction<MessageKey<typeof bescheidMessages>>

const PAYMENT: Record<
  number,
  { key: 'matched' | 'differs' | 'missing' | 'pending'; tone: ChipTone }
> = {
  [TaxNoticePaymentStatus.MATCHED]: { key: 'matched', tone: 'ok' },
  [TaxNoticePaymentStatus.DIFFERS]: { key: 'differs', tone: 'warn' },
  [TaxNoticePaymentStatus.MISSING]: { key: 'missing', tone: 'danger' },
  [TaxNoticePaymentStatus.PENDING]: { key: 'pending', tone: 'neutral' },
}

// «Налоги → Год и Bescheid → Bescheid» (§9.37): the year's Steuerbescheide against the return, their
// payments and the Einspruch draft. German: the pack's section year.bescheid.
export default function NoticesSection({ ov }: TaxSlotProps) {
  const year = ov.year?.year ?? 0
  const persons = ov.persons
  const t = useT(bescheidMessages)
  const invalidate = useInvalidateTax()
  const q = useQuery(NoticeService.method.listTaxNotices, { year })
  const refresh = useMutation(NoticeService.method.refreshTaxNotices, {
    onSettled: () => invalidate(),
  })
  const notices = q.data?.list?.notices ?? []
  return (
    <section data-testid="tax-bescheid" aria-labelledby="tax-bescheid-title" className={css.stack}>
      <div className={css.toolbar}>
        <h2 id="tax-bescheid-title" className={css.h2}>
          {t('b.title', { year })}
        </h2>
        <span className={css.grow} />
        <Button
          isDisabled={refresh.isPending}
          data-testid="tax-bescheid-refresh"
          onPress={() => refresh.mutate({})}
        >
          <Icon name="refresh" size={16} />
          {refresh.isPending ? t('b.refreshing') : t('b.refresh')}
        </Button>
      </div>
      <p className={css.muted}>{t('b.intro')}</p>
      {refresh.isSuccess && (
        <p className={css.muted} role="status">
          {t('b.queued')}
        </p>
      )}
      {q.isPending ? (
        <Skeleton rows={4} label={t('b.loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : notices.length === 0 ? (
        <p className={css.empty} data-testid="tax-bescheid-empty">
          <TextWithLink
            text={t('b.empty', { year })}
            to="/papers/documents"
            label={t('b.docsLink')}
          />
        </p>
      ) : (
        notices.map((n) => <NoticeCard key={n.id} t={t} n={n} persons={persons} year={year} />)
      )}
      <p className={css.muted}>
        <TextWithLink
          text={t('b.findingsHint')}
          to={taxPath(year, 'declaration', 'checks')}
          label={t('b.summaryLink')}
        />
      </p>
    </section>
  )
}

// A sentence with an in-app link in place of its {link} placeholder.
function TextWithLink({ text, to, label }: { text: string; to: string; label: string }) {
  const [before, after = ''] = text.split('{link}')
  return (
    <>
      {before}
      <Link to={to}>{label}</Link>
      {after}
    </>
  )
}

function NoticeCard({
  t,
  n,
  persons,
  year,
}: {
  t: BT
  n: TaxNotice
  persons: readonly TaxPerson[]
  year: number
}) {
  const { fmt } = useLocale()
  const [draft, setDraft] = useState(false)
  const name = (id: string | undefined) => persons.find((p) => p.userId === id)?.displayName ?? ''
  const cmp = n.comparison
  const unfavourable = cmp?.rows.some((r) => r.unfavourable) ?? false
  const taxDiff = num(cmp?.taxDiff)
  const assessment = n.kind === TaxNoticeKind.ASSESSMENT
  const appealWorth = assessment && (unfavourable || taxDiff > 10 || n.deviation)
  const refund = n.refund ? amt(n.refund) : undefined
  return (
    <article className={css.notice} data-testid="tax-notice">
      <div className={css.noticeHead}>
        <strong>{t(assessment ? 'b.kind.assessment' : 'b.kind.prepayment')}</strong>
        {n.taxYear ? <span> {n.taxYear}</span> : null}
        {n.issuedOn && <span className={css.muted}> · {fmt.date(n.issuedOn)}</span>}
        {n.finanzamt && <span className={css.muted}> · {n.finanzamt}</span>}
        <span className={css.chips}>
          {n.amended && <Chip tone="info">{t('b.amended')}</Chip>}
          {n.provisional && <Chip>{t('b.provisional')}</Chip>}
          {n.reviewReserve && <Chip>{t('b.review')}</Chip>}
          {n.visibility === Visibility.PRIVATE && <Chip tone="private">{t('b.private')}</Chip>}
          {!n.isMine && <Chip>{t('b.partner')}</Chip>}
          <DocLink id={n.documentId} className={css.ev} testId="tax-notice-doc">
            {t('b.open')}
          </DocLink>
        </span>
      </div>

      {assessment && (
        <dl className={css.facts}>
          {n.bekanntgabe && (
            <div>
              <dt>{t('b.bekanntgabe')}</dt>
              <dd>{fmt.date(n.bekanntgabe)}</dd>
            </div>
          )}
          {n.appealUntil && (
            <div data-testid="tax-notice-appeal">
              <dt>{t('b.appealUntil')}</dt>
              <dd className={n.appealOpen && appealWorth ? css.neg : undefined}>
                {fmt.date(n.appealUntil)}
                {!n.appealOpen && <span className={css.muted}> ({t('b.appealClosed')})</span>}
              </dd>
            </div>
          )}
          {refund && (
            <div data-testid="tax-notice-refund">
              <dt>{refund.startsWith('-') ? t('b.backpay') : t('b.refund')}</dt>
              <dd className={refund.startsWith('-') ? css.neg : css.pos}>
                {fmt.money(refund.replace(/^-/, ''))}
              </dd>
            </div>
          )}
        </dl>
      )}

      {cmp && (
        <>
          <h3 className={css.h3}>{t('b.compare')}</h3>
          <table className={css.cmpTable} data-testid="tax-notice-compare">
            <thead>
              <tr>
                <th>{t('b.field')}</th>
                <th className={css.r}>{t('b.ours')}</th>
                <th className={css.r}>{t('b.theirs')}</th>
                <th className={css.r}>{t('b.effect')}</th>
              </tr>
            </thead>
            <tbody>
              {cmp.rows.map((r) => (
                <tr
                  key={`${r.key}:${r.personUserId ?? ''}`}
                  data-testid="tax-notice-row"
                  className={r.unfavourable ? css.neg : undefined}
                >
                  <td>
                    <span lang="de">{r.label}</span>
                    {r.personUserId && name(r.personUserId) && (
                      <span className={css.muted}> · {name(r.personUserId)}</span>
                    )}
                    {r.unfavourable && (
                      <>
                        {' '}
                        <Chip tone="danger">{t('b.worse')}</Chip>
                      </>
                    )}
                  </td>
                  <td className={css.r}>{fmt.money(amt(r.ours))}</td>
                  <td className={css.r}>{fmt.money(amt(r.theirs))}</td>
                  <td className={css.r}>{r.unfavourable ? fmt.money(amt(r.effect)) : '—'}</td>
                </tr>
              ))}
              {cmp.hasTax && (
                <tr data-testid="tax-notice-total" className={taxDiff > 10 ? css.neg : undefined}>
                  <td>
                    <strong>{t('b.taxTotal')}</strong>
                  </td>
                  <td className={css.r}>{fmt.money(amt(cmp.oursTax))}</td>
                  <td className={css.r}>{fmt.money(amt(cmp.theirsTax))}</td>
                  <td className={css.r}>{taxDiff > 10 ? fmt.money(amt(cmp.taxDiff)) : '—'}</td>
                </tr>
              )}
            </tbody>
          </table>
          {cmp.rows.length === 0 && Math.abs(taxDiff) <= 10 && (
            <p className={css.muted}>{t('b.matches')}</p>
          )}
        </>
      )}

      {n.deviation && n.deviationText && (
        <blockquote className={css.quote} data-testid="tax-notice-deviation">
          <strong>{t('b.deviation')}</strong>
          <br />
          <span lang="de">{n.deviationText}</span>
        </blockquote>
      )}
      {n.provisional && n.provisions && (
        <p className={css.muted}>
          {t('b.provisions')}: {n.provisions}
        </p>
      )}
      {n.prepayments.length > 0 && (
        <p className={css.line} data-testid="tax-notice-prepayments">
          {t('b.prepayments')}:{' '}
          {n.prepayments.map((p) => `${fmt.date(p.due)} ${fmt.money(amt(p.amount))}`).join(' · ')}
        </p>
      )}
      {n.payments.length > 0 && <Payments t={t} payments={n.payments} year={year} />}
      {!n.isMine && <p className={css.muted}>{t('b.pay.hiddenNote')}</p>}
      {n.figures.length > 0 && (
        <details className={css.details}>
          <summary>{t('b.figures')}</summary>
          <ul>
            {n.figures.map((f) => (
              <li key={f.key}>
                <span lang="de">{f.label}</span>: {f.values.map((v) => fmt.money(v)).join(' / ')}
              </li>
            ))}
          </ul>
        </details>
      )}
      {assessment && (
        <div className={css.noticeActions}>
          <Button
            variant={appealWorth && n.appealOpen ? 'pri' : 'default'}
            data-testid="tax-einspruch-toggle"
            aria-expanded={draft}
            onPress={() => setDraft((d) => !d)}
          >
            {draft ? t('b.draftHide') : t('b.draft')}
          </Button>
        </div>
      )}
      {draft && <EinspruchDraft t={t} id={n.id} />}
    </article>
  )
}

function Payments({
  t,
  payments,
  year,
}: {
  t: BT
  payments: readonly TaxNoticePayment[]
  year: number
}) {
  const { fmt } = useLocale()
  return (
    <>
      <h3 className={css.h3}>{t('b.payments')}</h3>
      <ul className={css.payments} data-testid="tax-notice-payments">
        {payments.map((p) => {
          const st = PAYMENT[p.status] ?? PAYMENT[TaxNoticePaymentStatus.PENDING]
          return (
            <li key={`${p.kind}:${p.due}`} className={css.payment} data-testid="tax-notice-payment">
              <div className={css.grow}>
                {fmt.date(p.due)}
                <span className={css.muted}>
                  {' '}
                  ·{' '}
                  {t(
                    p.kind === TaxNoticePaymentKind.PREPAYMENT
                      ? 'b.pay.prepayment'
                      : 'b.pay.settlement',
                  )}
                </span>
              </div>
              <span className={css.numCell}>{fmt.money(amt(p.expected).replace(/^-/, ''))}</span>
              <Chip tone={st?.tone ?? 'neutral'}>{t(`b.pay.${st?.key ?? 'pending'}`)}</Chip>
              {p.transactionId && (
                <EvidenceLink
                  kind="transaction"
                  id={p.transactionId}
                  year={year}
                  className={css.ev}
                >
                  {t('b.pay.booking')}
                  {p.paidOn ? ` ${fmt.date(p.paidOn)}` : ''}
                  {p.paid ? ` · ${fmt.money(amt(p.paid).replace(/^-/, ''))}` : ''}
                </EvidenceLink>
              )}
            </li>
          )
        })}
      </ul>
    </>
  )
}

function EinspruchDraft({ t, id }: { t: BT; id: string }) {
  const [copied, setCopied] = useState(false)
  const q = useQuery(NoticeService.method.getTaxEinspruchDraft, { id })
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const text = q.data?.draft?.text
  if (text === undefined) return <Skeleton rows={4} label={t('b.draftLoading')} />
  return (
    <div className={css.draft} data-testid="tax-einspruch">
      <p className={css.muted}>{t('b.draftHint')}</p>
      <textarea
        className={css.draftText}
        readOnly
        rows={14}
        value={text}
        aria-label={t('b.draft')}
        lang="de"
      />
      <Button
        onPress={() => {
          void navigator.clipboard?.writeText(text).then(() => setCopied(true))
        }}
      >
        {copied ? t('b.copied') : t('b.copy')}
      </Button>
    </div>
  )
}
