import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useState } from 'react'
import { Link } from 'react-router'
import { links } from '../../app/links.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { Payslip, SalaryMatch } from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { PayslipChips, type T } from './IncomePage.tsx'
import s from './income.module.css'
import {
  amt,
  canonicalSlips,
  monthName,
  PayslipParser,
  salaryProblem,
  statusName,
} from './queries.ts'
import { SalaryPanel } from './SalaryParts.tsx'

type Tab = 'details' | 'salary' | 'copies'

// One payslip (?open=payslip:<id>): the payout in the head, its amounts and deductions, the salary
// credit it was matched with, and the copies and replaced readings collapsed into it; the footer
// opens its document (?open=document:) and lets the owner correct it. J/K move through the payslips
// that count; a copy opens too (from the copies tab).
export function PayslipDrawer({
  t,
  slips,
  matches,
  id,
  onMove,
  onFix,
  onClose,
}: {
  t: T
  slips: readonly Payslip[]
  matches: readonly SalaryMatch[]
  id: string | null
  onMove: (id: string) => void
  onFix: (id: string) => void
  onClose: () => void
}) {
  const { fmt, locale } = useLocale()
  const [tab, setTab] = useState<Tab>('details')
  const { rows, copies } = canonicalSlips(slips)
  const ids = rows.map((p) => p.id)
  const p = id ? slips.find((x) => x.id === id) : undefined
  const index = p ? ids.indexOf(p.id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const own = p ? (copies.get(p.id) ?? []) : []
  const match = p ? matches.find((m) => m.payslipId === p.id) : undefined
  const tabs: RecordTab<Tab>[] = p
    ? [
        { id: 'details', label: t('drawer.details'), render: () => <Details t={t} p={p} /> },
        {
          id: 'salary',
          label: t('salary.col'),
          ...(match && salaryProblem(match.status) ? { attn: true } : {}),
          render: () => <SalaryPanel t={t} m={match} mine={p.isMine} />,
        },
        ...(own.length > 0
          ? [
              {
                id: 'copies' as const,
                label: t('drawer.copies'),
                count: own.length,
                render: () => (
                  <ul className={s.rows}>
                    {own.map((c) => (
                      <li key={c.id} className={s.row} data-testid="payslip-copy-row">
                        <span className={s.colTight}>
                          <span className={s.title}>
                            {monthName(c.period, locale)}
                            <PayslipChips t={t} p={c} />
                          </span>
                          <span className={s.muted}>
                            {c.employer} · <Amount value={amt(c.gross)} tone="none" />
                          </span>
                        </span>
                        <span className={s.actions}>
                          <Button size="sm" variant="ghost" onPress={() => onMove(c.id)}>
                            {t('open')}
                          </Button>
                          {c.isMine && (
                            <Button
                              size="sm"
                              onPress={() => onFix(c.id)}
                              data-testid="payslip-copy-fix-open"
                            >
                              {t('wage.fix')}
                            </Button>
                          )}
                        </span>
                      </li>
                    ))}
                  </ul>
                ),
              },
            ]
          : []),
      ]
    : []
  return (
    <RecordDrawer
      open={id !== null && p !== undefined}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="wallet"
      testId="payslip-drawer"
      title={p ? `${monthName(p.period, locale)} · ${p.employer}` : undefined}
      amount={
        p ? (
          <Amount value={amt(p.payout ?? p.net)} currency={p.currency} size="xl" tone="none" />
        ) : undefined
      }
      meta={
        p ? (
          <span className={s.title}>
            <Chip tone={p.isMine ? 'private' : 'neutral'}>
              {p.isMine ? t('payroll.mine') : t('payroll.spouse')}
            </Chip>
            <span className={s.muted}>
              {p.visibility === Visibility.HOUSEHOLD
                ? t('payroll.household')
                : t('payroll.private')}
            </span>
            {statusName(p.status) !== 'canonical' && <PayslipChips t={t} p={p} />}
          </span>
        ) : undefined
      }
      byline={
        p ? (
          <span className={s.muted}>
            {p.parser === PayslipParser.LLM
              ? t('payroll.byModel')
              : p.parser === PayslipParser.MANUAL
                ? t('wage.manual')
                : 'DATEV'}
            {p.createdAt &&
              ` · ${t('drawer.added', { date: fmt.date(timestampDate(p.createdAt)) })}`}
          </span>
        ) : undefined
      }
      nav={{
        onPrev: prev ? () => onMove(prev) : undefined,
        onNext: next ? () => onMove(next) : undefined,
        index,
        total: ids.length,
      }}
      tabs={tabs}
      tab={tabs.some((x) => x.id === tab) ? tab : 'details'}
      onTabChange={setTab}
      footer={
        p ? (
          <div className={s.drawerFoot}>
            <Link
              className={s.docLink}
              to={links.record('document', p.documentId)}
              data-testid="payslip-document"
            >
              <Icon name="doc" size={16} />
              {t('drawer.document')}
            </Link>
            {p.isMine && (
              <Button variant="pri" onPress={() => onFix(p.id)} data-testid="payslip-fix-open">
                {t('wage.fix')}
              </Button>
            )}
          </div>
        ) : undefined
      }
    />
  )
}

// The amounts as the payslip prints them; one it does not print is left out.
function Details({ t, p }: { t: T; p: Payslip }) {
  const { fmt } = useLocale()
  const money = (m: Money | undefined) =>
    m ? <Amount value={amt(m)} currency={p.currency} tone="none" /> : undefined
  const rows: [string, ReturnType<typeof money> | string | undefined][] = [
    [t('wage.f.gross'), money(p.gross)],
    [t('wage.f.tax_gross'), money(p.taxGross)],
    [t('wage.f.lohnsteuer'), money(p.lohnsteuer)],
    [t('wage.f.soli'), money(p.soli)],
    [t('wage.f.kirchensteuer'), money(p.kirchensteuer)],
    ['KV', money(p.kv)],
    ['PV', money(p.pv)],
    ['RV', money(p.rv)],
    ['AV', money(p.av)],
    [t('wage.f.net'), money(p.net)],
    [t('wage.f.payout'), money(p.payout)],
    [t('payroll.bav'), money(p.bav)],
    [t('drawer.oneOff'), money(p.oneOff)],
    [t('drawer.ytd'), money(p.ytdTaxGross)],
    [
      t('drawer.taxClass'),
      p.taxClass
        ? `${p.taxClass}${p.faktor ? ` · ${t('drawer.faktor', { f: p.faktor })}` : ''}`
        : undefined,
    ],
    [t('drawer.issued'), p.issuedOn ? fmt.date(p.issuedOn) : undefined],
  ]
  return (
    <div className={s.col}>
      {p.review.length > 0 && (
        <p className={s.notice} data-testid="payslip-review-reasons">
          {t('drawer.review', {
            reasons: p.review.map((r) => t(`wage.r.${r}` as Parameters<T>[0])).join(', '),
          })}
        </p>
      )}
      {p.covered && <p className={s.muted}>{t('drawer.covered')}</p>}
      <dl className={s.kv}>
        {rows
          .filter(([, v]) => v !== undefined)
          .map(([k, v]) => (
            <div key={k} className={s.kvRow}>
              <dt>{k}</dt>
              <dd>{v}</dd>
            </div>
          ))}
      </dl>
      {p.equity && (
        <p className={s.muted}>
          {t('wage.equity', { amount: fmt.money(amt(p.equity), p.currency) })}
        </p>
      )}
      {p.benefits.length > 0 && (
        <>
          <h3 className={s.sub}>{t('drawer.benefits')}</h3>
          <ul className={s.rows}>
            {p.benefits.map((b) => (
              <li key={`${b.code ?? ''}-${b.label}`} className={s.row}>
                <span>{b.label}</span>
                <Amount value={amt(b.amount)} currency={p.currency} tone="none" />
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  )
}
