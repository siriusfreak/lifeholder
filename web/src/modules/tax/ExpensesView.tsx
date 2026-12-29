import { useQuery } from '@connectrpc/connect-query'
import { lazy, Suspense } from 'react'
import { NavLink } from 'react-router'
import type { TaxOverview } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  MedicalService,
  NebenkostenService,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import {
  InsuranceService,
  InsuranceStatus,
} from '../../gen/lifeholder/taxinsurance/v1/taxinsurance_pb.ts'
import { PurchaseService } from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { TripService } from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import {
  UnterhaltRecipientStatus,
  UnterhaltService,
} from '../../gen/lifeholder/taxunterhalt/v1/taxunterhalt_pb.ts'
import { ArbeitszimmerService } from '../../gen/lifeholder/taxworkroom/v1/taxworkroom_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon, type IconName } from '../../ui/icons.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { useCatalogue } from './catalogue.tsx'
import { messages } from './i18n.ts'
import { type ExpenseSection, SECTIONS, taxPath } from './paths.ts'
import { purchaseInput } from './purchaseQuery.ts'
import css from './tax.module.css'

const TripsSection = lazy(() => import('./TripsSection.tsx'))
const UnterhaltSection = lazy(() => import('./UnterhaltSection.tsx'))
const WorkroomSection = lazy(() => import('./WorkroomSection.tsx'))
const InsurancesSection = lazy(() => import('./InsurancesSection.tsx'))
const MedicalSection = lazy(() => import('./MedicalSection.tsx'))
const NebenkostenSection = lazy(() => import('./NebenkostenSection.tsx'))
const PurchasesSection = lazy(() => import('./PurchasesSection.tsx'))

const ICONS: Record<ExpenseSection, IconName> = {
  purchases: 'receipt',
  workroom: 'home',
  trips: 'calendar',
  insurances: 'shield',
  medical: 'heart',
  unterhalt: 'users',
  nebenkosten: 'bolt',
}

// How many records each section holds, for the menu (papers/tax.html: «Покупки 14»): the lines
// that wait for a decision, the year's room setup, the trips, the policies that count, the
// Krankheitskosten lines, the people supported and the Nebenkosten statements. The queries are the
// ones the sections run, so opening a section reads them from the cache.
function useCounts(year: number): Record<ExpenseSection, number | undefined> {
  const purchases = useQuery(PurchaseService.method.listTaxPurchases, purchaseInput(year))
  const workroom = useQuery(ArbeitszimmerService.method.getTaxArbeitszimmer, { year })
  const trips = useQuery(TripService.method.listTaxTrips, { year })
  const insurances = useQuery(InsuranceService.method.listTaxInsurances, { year })
  const medical = useQuery(MedicalService.method.getTaxMedical, { year })
  const unterhalt = useQuery(UnterhaltService.method.getTaxUnterhalt, { year })
  const nebenkosten = useQuery(NebenkostenService.method.listTaxNebenkosten, {})
  return {
    purchases: purchases.data?.overview?.groups.reduce((a, g) => a + g.count, 0),
    workroom: workroom.data ? (workroom.data.status?.setup ? 1 : 0) : undefined,
    trips: trips.data?.overview?.trips.length,
    insurances: insurances.data?.overview?.insurances.filter(
      (x) => x.status !== InsuranceStatus.DISMISSED,
    ).length,
    medical: medical.data?.overview?.lines.length,
    unterhalt: unterhalt.data?.overview?.recipients.filter(
      (r) => r.status !== UnterhaltRecipientStatus.DISMISSED,
    ).length,
    nebenkosten: nebenkosten.data?.list?.statements.length,
  }
}

// «Налоги → Расходы» (papers/tax.html, the second artboard): the sections in a menu at the left
// with their counts (a list of its own on a phone) and the section's page.
export default function ExpensesView({
  ov,
  section,
}: {
  ov: TaxOverview
  section: ExpenseSection | undefined
}) {
  const year = ov.year?.year ?? 0
  const t = useT(messages)
  const counts = useCounts(year)
  const cat = useCatalogue()
  return (
    <div className={css.subLayout} data-section={section ?? ''}>
      <nav className={css.subnav} aria-label={t('tab.expenses')} data-testid="tax-expenses-nav">
        {cat.sections('expenses', SECTIONS.expenses).map(({ key: x, label }) => (
          <NavLink
            key={x}
            to={taxPath(year, 'expenses', x)}
            className={css.subnavItem}
            data-testid={`tax-expenses-${x}`}
          >
            <Icon name={ICONS[x]} size={16} />
            <span className={css.grow}>{label}</span>
            <span className={css.navCount} data-testid={`tax-expenses-count-${x}`}>
              {counts[x] === undefined ? '' : counts[x] === 0 ? '—' : counts[x]}
            </span>
            <span className={css.chevron} aria-hidden="true">
              <Icon name="chevron" size={14} />
            </span>
          </NavLink>
        ))}
      </nav>
      <div className={css.subContent}>
        {/* A phone shows a section without the menu: the way back to it. */}
        {section !== undefined && (
          <NavLink
            to={taxPath(year, 'expenses')}
            end
            className={css.subBack}
            data-testid="tax-expenses-back"
          >
            <Icon name="chevronLeft" size={16} />
            {t('expenses.allSections')}
          </NavLink>
        )}
        {section === undefined ? (
          <p className={css.subHint} data-testid="tax-expenses-hint">
            {t('expenses.hint')}
          </p>
        ) : (
          <Suspense fallback={<Skeleton rows={6} label={t('load.loading')} />}>
            {section === 'trips' ? (
              <TripsSection year={year} />
            ) : section === 'nebenkosten' ? (
              <NebenkostenSection year={year} />
            ) : section === 'medical' ? (
              <MedicalSection t={t} ov={ov} />
            ) : section === 'insurances' ? (
              <InsurancesSection t={t} ov={ov} />
            ) : section === 'workroom' ? (
              <WorkroomSection year={year} />
            ) : section === 'unterhalt' ? (
              <UnterhaltSection year={year} />
            ) : (
              <PurchasesSection t={t} ov={ov} />
            )}
          </Suspense>
        )}
      </div>
    </div>
  )
}
