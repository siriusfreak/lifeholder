import { useQuery } from '@connectrpc/connect-query'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type TaxBAVCheck,
  TaxBavCheckStatus,
  type TaxChecks,
  type TaxElsterNotice,
  type TaxFreibetrag,
  TaxFreibetragVariant,
  type TaxFSAProposal,
  TaxKiStCheckStatus,
  TaxService,
} from '../../../gen/lifeholder/tax/v1/tax_pb.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { amt, num, type TaxSlotProps } from '../../../modules/tax/packApi.ts'
import { Card } from '../../../ui/kit/Card.tsx'
import { Chip, type ChipTone } from '../../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { checksMessages } from './checksI18n.ts'
import css from './tax.module.css'

type CT = TFunction<MessageKey<typeof checksMessages>>

const BAV: Record<number, { key: 'ok' | 'low' | 'below' | 'none' | 'no_savings'; tone: ChipTone }> =
  {
    [TaxBavCheckStatus.OK]: { key: 'ok', tone: 'ok' },
    [TaxBavCheckStatus.LOW]: { key: 'low', tone: 'warn' },
    [TaxBavCheckStatus.BELOW]: { key: 'below', tone: 'danger' },
    [TaxBavCheckStatus.NONE]: { key: 'none', tone: 'warn' },
    [TaxBavCheckStatus.NO_SAVINGS]: { key: 'no_savings', tone: 'neutral' },
  }

// The small checks of the year (§9.64) under the findings of «Декларация → проверки»: the bAV
// employer subsidy, the projected §39a Freibetrag, the ELSTER notice mails, the
// Freistellungsauftrag split and church tax. German: the pack's cards of declaration.checks.
export default function SmallChecks({ ov }: TaxSlotProps) {
  const year = ov.year?.year ?? 0
  const t = useT(checksMessages)
  const q = useQuery(TaxService.method.getTaxChecks, { year })
  if (q.isError) {
    return (
      <div data-testid="tax-checks-error">
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      </div>
    )
  }
  const ch = q.data?.checks
  if (!ch) return <Skeleton rows={4} />
  return (
    <section className={css.checks} data-testid="tax-checks" aria-label={t('ck.section')}>
      <FreibetragCard t={t} fb={ch.freibetrag} />
      <ElsterCard t={t} notices={ch.elster} />
      <BAVCard t={t} rows={ch.bav} />
      <FSACard t={t} fsa={ch.fsa} />
      <KiStCard t={t} ch={ch} />
    </section>
  )
}

function Vis({ t, v }: { t: CT; v: Visibility }) {
  return <Chip>{v === Visibility.HOUSEHOLD ? t('ck.shared') : t('ck.private')}</Chip>
}

function BAVCard({ t, rows }: { t: CT; rows: readonly TaxBAVCheck[] }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="tax-checks-bav">
      <Card title={t('ck.bav.title')}>
        <p className={css.muted}>{t('ck.bav.intro')}</p>
        {rows.length === 0 ? (
          <p className={css.muted}>{t('ck.bav.empty')}</p>
        ) : (
          rows.map((r) => {
            const st = BAV[r.status] ?? BAV[TaxBavCheckStatus.OK]
            return (
              <div
                key={`${r.personUserId}|${r.employer}`}
                className={css.checkRow}
                data-testid="tax-checks-bav-row"
              >
                <div className={css.checkHead}>
                  <strong>
                    {r.person} · {r.employer}
                  </strong>
                  <span data-testid="tax-checks-bav-status">
                    <Chip tone={st?.tone ?? 'neutral'}>
                      {t(`ck.bav.status.${st?.key ?? 'ok'}`)}
                    </Chip>
                  </span>
                  <Vis t={t} v={r.visibility} />
                </div>
                <dl className={css.facts}>
                  <div>
                    <dt>{t('ck.bav.conversion')}</dt>
                    <dd>
                      {fmt.money(amt(r.conversion))} · {t('ck.bav.months', { n: r.months })}
                    </dd>
                  </div>
                  <div>
                    <dt>{t('ck.bav.employer')}</dt>
                    <dd>{fmt.money(amt(r.employerPaid))}</dd>
                  </div>
                  <div>
                    <dt>{t('ck.bav.due')}</dt>
                    <dd>
                      {fmt.money(amt(r.due))} ({fmt.number(Number(r.dueRate) * 100, 1)} %)
                    </dd>
                  </div>
                  <div>
                    <dt>{t('ck.bav.ratio')}</dt>
                    <dd data-testid="tax-checks-bav-ratio">
                      {fmt.number(Number(r.ratio) * 100, 1)} %
                    </dd>
                  </div>
                </dl>
              </div>
            )
          })
        )}
      </Card>
    </div>
  )
}

function FreibetragCard({ t, fb }: { t: CT; fb: TaxFreibetrag | undefined }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="tax-checks-freibetrag">
      <Card title={t('ck.fb.title')}>
        {!fb ? (
          <p className={css.muted}>{t('ck.fb.none')}</p>
        ) : (
          <>
            <p className={css.muted} data-testid="tax-checks-fb-intro">
              {t(
                fb.variant === TaxFreibetragVariant.CURRENT
                  ? 'ck.fb.intro.current'
                  : 'ck.fb.intro.next',
                {
                  base: fb.baseYear,
                  target: fb.targetYear,
                  opens: fmt.date(fb.opensOn),
                  deadline: fmt.date(fb.deadline),
                },
              )}
            </p>
            <ul className={css.factList}>
              {fb.persons.map((p) => (
                <li key={p.personUserId} data-testid="tax-checks-fb-person">
                  <strong>{p.person}</strong>
                  <dl className={css.facts}>
                    <div>
                      <dt>{t('ck.fb.wk')}</dt>
                      <dd>{fmt.money(amt(p.wkOver))}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fb.share')}</dt>
                      <dd>{fmt.money(p.share)}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fb.total')}</dt>
                      <dd>{fmt.money(amt(p.total))}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fb.net')}</dt>
                      <dd>{fmt.money(amt(p.netMonthly))}</dd>
                    </div>
                  </dl>
                </li>
              ))}
            </ul>
            <p className={css.muted}>
              {t('ck.fb.parts', {
                sa: fmt.money(amt(fb.sa)),
                agb: fmt.money(amt(fb.agb)),
                c35a: fmt.money(amt(fb.credit35aX4)),
              })}
            </p>
            <p className={css.line} data-testid="tax-checks-fb-test">
              {t('ck.fb.test', {
                sum: fmt.money(amt(fb.testSum)),
                limit: fmt.money(amt(fb.limit)),
              })}{' '}
              <Chip tone={fb.eligible ? 'ok' : 'neutral'}>
                {fb.eligible ? t('ck.fb.eligible') : t('ck.fb.notEligible')}
              </Chip>
            </p>
            <p className={css.muted}>{t('ck.fb.mandatory')}</p>
          </>
        )}
      </Card>
    </div>
  )
}

function FSACard({ t, fsa }: { t: CT; fsa: TaxFSAProposal | undefined }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="tax-checks-fsa">
      <Card title={t('ck.fsa.title')}>
        {!fsa ? (
          <p className={css.muted}>{t('ck.fsa.empty')}</p>
        ) : (
          <>
            <p className={css.muted}>
              {t(fsa.joint ? 'ck.fsa.intro.joint' : 'ck.fsa.intro.single', {
                limit: fmt.money(amt(fsa.limit)),
              })}
            </p>
            {fsa.needsChange && (
              <p className={css.warn} data-testid="tax-checks-fsa-change">
                {t('ck.fsa.change')}
              </p>
            )}
            <ul className={css.factList}>
              {fsa.rows.map((r) => (
                <li key={r.broker} data-testid="tax-checks-fsa-row">
                  <strong>{r.broker}</strong>
                  <dl className={css.facts}>
                    <div>
                      <dt>{t('ck.fsa.income')}</dt>
                      <dd>{fmt.money(amt(r.income))}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fsa.used')}</dt>
                      <dd>{fmt.money(amt(r.used))}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fsa.withheld')}</dt>
                      <dd>{fmt.money(amt(r.withheld))}</dd>
                    </div>
                    <div>
                      <dt>{t('ck.fsa.proposed')}</dt>
                      <dd>
                        <strong>{fmt.money(amt(r.proposed))}</strong>
                      </dd>
                    </div>
                  </dl>
                </li>
              ))}
            </ul>
            {num(fsa.foreign) > 0 && (
              <p className={css.muted}>
                {t('ck.fsa.foreign', { amount: fmt.money(amt(fsa.foreign)) })}
              </p>
            )}
          </>
        )}
      </Card>
    </div>
  )
}

function KiStCard({ t, ch }: { t: CT; ch: TaxChecks }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="tax-checks-kist">
      <Card title={t('ck.kist.title')}>
        {ch.kist.length === 0 ? (
          <p className={css.muted}>{t('ck.kist.ok')}</p>
        ) : (
          ch.kist.map((k) => (
            <p key={k.personUserId} className={css.line} data-testid="tax-checks-kist-row">
              {k.status === TaxKiStCheckStatus.WITHHELD
                ? t('ck.kist.withheld', {
                    person: k.person,
                    wage: fmt.money(amt(k.wage)),
                    capital: fmt.money(amt(k.capital)),
                    set: k.churchSet ? t('ck.kist.set') : t('ck.kist.unset'),
                  })
                : t('ck.kist.notWithheld', { person: k.person })}{' '}
              <Vis t={t} v={k.visibility} />
            </p>
          ))
        )}
      </Card>
    </div>
  )
}

function ElsterCard({ t, notices }: { t: CT; notices: readonly TaxElsterNotice[] }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="tax-checks-elster">
      <Card title={t('ck.elster.title')}>
        <p className={css.muted}>{t('ck.elster.intro')}</p>
        {notices.length === 0 ? (
          <p className={css.muted}>{t('ck.elster.empty')}</p>
        ) : (
          notices.map((n) => (
            <div key={n.emailId} className={css.checkRow} data-testid="tax-checks-elster-row">
              <div className={css.checkHead}>
                <strong>
                  {t('ck.elster.provided', { date: fmt.date(n.providedOn) })}
                  {n.taxYear ? ` · ${t('ck.elster.year', { year: n.taxYear })}` : ''}
                </strong>
                <span data-testid="tax-checks-elster-status">
                  <Chip tone={n.noticeId ? 'ok' : n.appealOpen ? 'warn' : 'neutral'}>
                    {n.noticeId
                      ? t('ck.elster.matched')
                      : n.appealOpen
                        ? t('ck.elster.missing')
                        : t('ck.elster.closed')}
                  </Chip>
                </span>
              </div>
              <dl className={css.facts}>
                <div>
                  <dt>{t('ck.elster.bekanntgabe')}</dt>
                  <dd>{fmt.date(n.bekanntgabe)}</dd>
                </div>
                <div>
                  <dt>{t('ck.elster.appeal')}</dt>
                  <dd data-testid="tax-checks-elster-appeal">{fmt.date(n.appealUntil)}</dd>
                </div>
              </dl>
            </div>
          ))
        )}
      </Card>
    </div>
  )
}
