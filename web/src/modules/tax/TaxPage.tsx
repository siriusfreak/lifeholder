import { lazy, Suspense, useMemo, useState } from 'react'
import { Navigate, useLocation, useNavigate, useParams } from 'react-router'
import { AssessmentChoice, type TaxOverview } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { EmptyState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SectionTabs } from '../../ui/kit/SectionTabs.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import {
  CatalogueProvider,
  catalogueOf,
  useLabelsFollowLocale,
  useTaxCatalogue,
} from './catalogue.tsx'
import { exportUrl } from './exports.ts'
import { messages } from './i18n.ts'
import { packSections } from './packSlot.tsx'
import {
  defaultSection,
  defaultYear,
  type ExpenseSection,
  isSection,
  isView,
  nearestYear,
  parseYear,
  type Section,
  TAX_BASE,
  taxPath,
  VIEWS,
  type View,
} from './paths.ts'
import { useOverview, useTaxYears } from './rpc.ts'
import type { T } from './shared.tsx'
import css from './tax.module.css'

// The views load on first use: Расходы still carries the old expense pages (T7.4 rewrites them).
const SummaryView = lazy(() => import('./SummaryView.tsx'))
const ExpensesView = lazy(() => import('./ExpensesView.tsx'))
const DeclarationView = lazy(() => import('./DeclarationView.tsx'))
const YearView = lazy(() => import('./YearView.tsx'))

// «Бумаги и дела → Налоги» (papers/tax.html, PLAN §2.2 and §3 stage 7): the year, its four views
// as tabs (Сводка · Расходы · Декларация · Год и Bescheid, each its own address, paths.ts), the
// disclaimer as a banner, and the view. Everything is the household's; the estimate is the
// caller's view of the year (a spouse's private data stays theirs).
export function TaxPage() {
  const t = useT(messages)
  const errorText = useDescribeError(messages)
  const { year: yp, view: vp, section: sp } = useParams()
  const { search } = useLocation()
  const navigate = useNavigate()
  const years = useTaxYears()
  const asked = parseYear(yp)
  const list = (years.data?.years ?? []).map((y) => y.year)
  const known = asked !== null && list.includes(asked)
  const overview = useOverview(known ? asked : 0, known)
  // The lists and labels of the year's tax system: the views wait for them, so no key shows
  // before its label, and a catalogue that fails to load is the page's error (without it the
  // pickers would be empty).
  const catalogue = useTaxCatalogue(known ? asked : 0, known)
  const cat = useMemo(() => catalogueOf(catalogue.data?.catalogue), [catalogue.data])
  useLabelsFollowLocale()

  // An address that names no view, a wrong section or a year without parameters: the nearest one
  // that exists. A section is the core's or one a country pack of the build adds (the year's
  // view sends a section its own pack does not have to the view's first).
  if (asked === null) return <Navigate replace to={`${TAX_BASE}${search}`} />
  if (!isView(vp)) return <Navigate replace to={taxPath(asked, 'summary')} />
  const view: View = vp
  const isKnown = (s: string) =>
    isSection(view, s) || (view !== 'summary' && packSections(view).includes(s))
  const fix = sp === undefined ? defaultSection(view) : isKnown(sp) ? null : defaultSection(view)
  if (fix !== null && fix !== undefined && fix !== sp) {
    return <Navigate replace to={`${taxPath(asked, view, fix)}${search}`} />
  }
  if (sp !== undefined && !isKnown(sp)) {
    return <Navigate replace to={`${taxPath(asked, view)}${search}`} />
  }
  const section = sp as Section | undefined
  if (years.isSuccess && !known) {
    const near = nearestYear(list, asked) ?? defaultYear(years.data.years)
    if (near === undefined)
      return <EmptyState title={t('years.none')} message={t('years.noneHint')} />
    return <Navigate replace to={`${taxPath(near, view, section)}${search}`} />
  }

  const ov = overview.data?.overview
  const failed = years.isError
    ? years
    : overview.isError
      ? overview
      : catalogue.isError
        ? catalogue
        : undefined
  const go = (y: number) => {
    const to = list.includes(y) ? y : nearestYear(list, y)
    if (to !== undefined && to !== asked) navigate(taxPath(to, view, section))
  }
  return (
    <div className={css.page} data-testid="tax-page">
      <Header t={t} year={asked} years={list} ov={ov} onYear={go} />
      {ov && <Disclaimer t={t} ov={ov} />}
      <SectionTabs
        label={t('view.label')}
        items={VIEWS.map((v) => ({
          id: v,
          label: t(`tab.${v}`),
          to: taxPath(asked, v, defaultSection(v)),
          current: v === view,
          testId: `tax-tab-${v}`,
          ...(v === 'declaration' && ov && (ov.findings?.open ?? 0) > 0
            ? { count: ov.findings?.open ?? 0, attn: (ov.findings?.urgent ?? 0) > 0 }
            : {}),
        }))}
      />
      {failed ? (
        <div className={css.loadError} role="alert" data-testid="tax-error">
          <p className={css.loadErrorText}>
            {t('load.error', { reason: errorText(failed.error) })}
          </p>
          <Button size="sm" onPress={() => void failed.refetch()}>
            {t('load.retry')}
          </Button>
        </div>
      ) : !ov || catalogue.isPending ? (
        <div data-testid="tax-loading">
          <Skeleton rows={6} label={t('load.loading')} />
        </div>
      ) : (
        <CatalogueProvider value={cat}>
          <Suspense fallback={<Skeleton rows={6} label={t('load.loading')} />}>
            <div className={css.view} data-testid={`tax-view-${view}`}>
              {view === 'summary' && <SummaryView t={t} ov={ov} />}
              {view === 'expenses' && (
                <ExpensesView ov={ov} section={section as ExpenseSection | undefined} />
              )}
              {view === 'declaration' && (
                <DeclarationView t={t} ov={ov} section={(section ?? 'items') as never} />
              )}
              {view === 'year' && (
                <YearView t={t} ov={ov} section={(section ?? 'params') as never} />
              )}
            </div>
          </Suspense>
        </CatalogueProvider>
      )}
    </div>
  )
}

// The page's head (papers/tax.html .page-head): «Налоги» with the kind of assessment, the lead,
// the year, the help and the export for ELSTER.
function Header({
  t,
  year,
  years,
  ov,
  onYear,
}: {
  t: T
  year: number
  years: readonly number[]
  ov: TaxOverview | undefined
  onYear: (y: number) => void
}) {
  const assessment = ov?.year?.assessment
  const kind =
    assessment === AssessmentChoice.SEPARATE
      ? t('head.separate')
      : assessment === AssessmentChoice.JOINT || ov?.joint
        ? t('head.joint')
        : t('head.single')
  return (
    <div className={css.head}>
      <PageHeader title={t('nav.title')}>
        <div className={css.headActions}>
          <PeriodPicker
            label={t('year.label')}
            value={{ kind: 'year', year }}
            granularity="year"
            presets={[]}
            minYear={Math.min(year, ...years)}
            years={years}
            testId="tax-year"
            onChange={(v) => {
              if (v.kind === 'year') onYear(v.year)
            }}
          />
          <HelpPopover title={t('help.title')} testId="tax-help">
            {t('help.body')}
          </HelpPopover>
          <a className={css.export} href={exportUrl(year, 'csv')} download data-testid="tax-export">
            <Icon name="upload" size={16} />
            {t('head.export')}
          </a>
        </div>
      </PageHeader>
      <p className={css.lead}>
        <span className={css.kind}>
          {t('page.title')}, {kind}
        </span>{' '}
        · {t('head.lead')}
      </p>
    </div>
  )
}

// The disclaimer as one line over the views (PLAN §3 stage 7: a banner instead of the permanent
// block): not tax advice, the deadline; «Подробнее» unfolds the rest.
function Disclaimer({ t, ov }: { t: T; ov: TaxOverview }) {
  const { fmt } = useLocale()
  const [open, setOpen] = useState(false)
  const kind = ov.year?.withAdvisor ? 'advisor' : 'filing'
  const due = ov.deadlines.find((d) => d.kindKey === kind)
  const voluntary = ov.deadlines.find((d) => d.kindKey === 'voluntary')
  const deadline =
    due && due.due < ov.today && voluntary && kind === 'filing'
      ? t('disclaimer.passed', { date: fmt.date(due.due), voluntary: fmt.date(voluntary.due) })
      : due
        ? t('disclaimer.deadline', { date: fmt.date(due.due) })
        : ''
  return (
    <div className={css.banner} role="note" data-testid="tax-disclaimer">
      <span className={css.bannerIcon} aria-hidden="true">
        <Icon name="info" size={16} />
      </span>
      <div className={css.bannerText}>
        <p>
          {t('banner.short')} {deadline}
        </p>
        {open && (
          <p data-testid="tax-disclaimer-more">
            {t('disclaimer')}{' '}
            {t('disclaimer.params', { year: ov.year?.year ?? '', version: ov.paramsVersion })}
          </p>
        )}
      </div>
      <button
        type="button"
        className={css.bannerToggle}
        aria-expanded={open}
        data-testid="tax-disclaimer-toggle"
        onClick={() => setOpen((o) => !o)}
      >
        {open ? t('banner.less') : t('banner.more')}
      </button>
    </div>
  )
}
