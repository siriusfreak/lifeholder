import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Assessment,
  type Citation,
  CitationKind,
  Severity,
  type SheetLine,
  type TaxFinding,
  TaxFindingStatus,
  type TaxOverview,
  type TaxPerson,
  UpdateTaxFindingRequestStatus,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SectionTabs } from '../../ui/kit/SectionTabs.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { useCatalogue } from './catalogue.tsx'
import { exportUrl } from './exports.ts'
import { ItemsTab } from './ItemsTab.tsx'
import { messages } from './i18n.ts'
import { formChip, PackCards, useTaxPack } from './packSlot.tsx'
import {
  EvidenceLink,
  evidenceHref,
  FindingCitations,
  LawLink,
  payrollPath,
  whoLabel,
} from './parts.tsx'
import { type DeclarationSection, SECTIONS, taxPath } from './paths.ts'
import {
  amt,
  groupCitations,
  isPayslip,
  num,
  refParts,
  TaxService,
  useInvalidateTax,
} from './rpc.ts'
import { evidenceLabel, plural, type T } from './shared.tsx'
import css from './tax.module.css'

// «Налоги → Декларация»: позиции (the items, DeclarationView's ItemsTab), лист (the filing sheet
// per Anlage with its exports) and проверки (the rules' findings with their actions, and the
// small checks of the year).
export default function DeclarationView({
  t,
  ov,
  section,
}: {
  t: T
  ov: TaxOverview
  section: DeclarationSection
}) {
  const year = ov.year?.year ?? 0
  const cat = useCatalogue()
  return (
    <>
      <div className={css.subTabs}>
        <SectionTabs
          size="sm"
          label={t('tab.declaration')}
          items={cat.sections('declaration', SECTIONS.declaration).map(({ key: x, label }) => ({
            id: x,
            label,
            to: taxPath(year, 'declaration', x),
            current: x === section,
            testId: `tax-section-${x}`,
            ...(x === 'items' && ov.items && ov.items.suggested > 0
              ? { count: ov.items.suggested, attn: ov.items.suggested > 0 }
              : {}),
            ...(x === 'checks' && ov.findings && ov.findings.open > 0
              ? { count: ov.findings.open, attn: ov.findings.urgent > 0 }
              : {}),
          }))}
        />
      </div>
      {section === 'items' && <ItemsTab t={t} ov={ov} />}
      {section === 'sheet' && <SheetTab t={t} year={year} persons={ov.persons} />}
      {section === 'checks' && <ChecksTab t={t} ov={ov} />}
    </>
  )
}

// ---- лист ----

const sheetSchema = { anlage: param.string({ max: 32 }) }

// Filing sheet (research option A): one tab per Anlage, lines with Kennzahl, German label, value
// and sources, grouped per person; CSV download and a printable page for typing into Mein ELSTER.
// The sources sit under the label, so the table has three narrow columns and never runs past a
// phone's width (PLAN §3 stage 7: the sheet's overflow).
function SheetTab({ t, year, persons }: { t: T; year: number; persons: readonly TaxPerson[] }) {
  const cat = useCatalogue()
  const [p, set] = useUrlState(sheetSchema)
  const q = useQuery(TaxService.method.getTaxSheet, { year })
  const sheet = q.data?.sheet
  const lines = sheet?.lines ?? []
  // The Anlagen in the order the year's catalogue lists them; a form it does not list last.
  const forms = (cat.data?.forms ?? []).map((f) => f.key)
  const present = forms
    .filter((f) => lines.some((l) => l.form === f))
    .concat([...new Set(lines.map((l) => l.form))].filter((f) => !forms.includes(f)))
  const form = present.includes(p.anlage)
    ? p.anlage
    : present.includes('N')
      ? 'N'
      : (present[0] ?? 'main')
  const shown = lines.filter((l) => l.form === form)
  const groups = groupByPerson(shown)
  return (
    <section data-testid="tax-sheet" aria-labelledby="tax-sheet-title" className={css.sheet}>
      <div className={css.toolbar}>
        <h2 id="tax-sheet-title" className={css.h2}>
          {t('view.sheet')}
        </h2>
        {sheet && (
          <span className={css.muted}>
            {t('sheet.assessment', {
              kind: t(
                sheet.assessment === Assessment.SEPARATE ? 'assess.separate' : 'assess.joint',
              ),
            })}
          </span>
        )}
        <span className={css.grow} />
        <a
          className={`kit-button ${css.btnLink}`}
          href={exportUrl(year, 'csv')}
          download
          data-testid="tax-sheet-csv"
        >
          <Icon name="upload" size={16} />
          {t('sheet.csv')}
        </a>
        <a
          className={`kit-button ${css.btnLink}`}
          href={exportUrl(year, 'html')}
          target="_blank"
          rel="noopener noreferrer"
          data-testid="tax-sheet-print"
        >
          {t('sheet.print')}
        </a>
      </div>
      {q.isPending ? (
        <Skeleton rows={6} label={t('load.loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <>
          <div className={css.anlagen} role="tablist" aria-label={t('sheet.label')}>
            {present.map((f) => (
              <button
                key={f}
                type="button"
                role="tab"
                aria-selected={f === form}
                className={css.anlage}
                data-testid={`tax-sheet-tab-${f}`}
                onClick={() => set({ anlage: f })}
              >
                {cat.form(f)}
              </button>
            ))}
          </div>
          {shown.length === 0 ? (
            <p className={css.empty}>{t('sheet.empty')}</p>
          ) : (
            groups.map(([person, ls]) => (
              <div
                key={person ?? 'household'}
                role="tabpanel"
                data-testid="tax-sheet-group"
                className={css.sheetGroup}
              >
                {(groups.length > 1 || person) && form !== 'main' && (
                  <h3 className={css.h3}>
                    {cat.form(form)} · {whoLabel(t, person ?? undefined, persons)}
                  </h3>
                )}
                <table className={css.sheetTable}>
                  <thead>
                    <tr>
                      <th className={css.kz}>{t('sheet.kz')}</th>
                      <th>{t('sheet.field')}</th>
                      <th className={css.r}>{t('sheet.value')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {ls.map((l) => (
                      <Line
                        key={`${l.field}:${l.personUserId ?? ''}`}
                        t={t}
                        l={l}
                        year={year}
                        persons={persons}
                      />
                    ))}
                  </tbody>
                </table>
              </div>
            ))
          )}
        </>
      )}
    </section>
  )
}

function groupByPerson(lines: readonly SheetLine[]): [string | null, SheetLine[]][] {
  const out = new Map<string | null, SheetLine[]>()
  for (const l of lines) {
    // Mantelbogen lines of a person (religion) stay in the household table.
    const key = l.form === 'main' ? null : (l.personUserId ?? null)
    out.set(key, [...(out.get(key) ?? []), l])
  }
  return [...out.entries()]
}

function Line({
  t,
  l,
  year,
  persons,
}: {
  t: T
  l: SheetLine
  year: number
  persons: readonly TaxPerson[]
}) {
  const label =
    l.form === 'main' && l.personUserId
      ? `${l.label} (${whoLabel(t, l.personUserId, persons)})`
      : l.label
  return (
    <tr data-testid="tax-sheet-line" data-field={l.field}>
      <td className={css.kz}>
        {l.kz || '—'}
        {l.kz && !l.kzVerified && (
          <abbr className={css.unverified} title={t('sheet.unverified')}>
            *
          </abbr>
        )}
      </td>
      <td className={css.fieldCell}>
        <span lang="de">{label}</span>
        {l.sources.length > 0 && <SheetSources t={t} year={year} sources={l.sources} />}
      </td>
      <td className={`${css.r} ${css.value}`}>
        {l.unit === 'EUR' ? (
          <Amount value={l.value} />
        ) : l.unit === 'km' ? (
          `${l.value} km`
        ) : (
          l.value
        )}
      </td>
    </tr>
  )
}

// A line's sources. Citations of one source come as one chip with their count: an employer's
// payslips open the year's payslips, its other records unfold into numbered links beside it.
function SheetSources({ t, year, sources }: { t: T; year: number; sources: readonly Citation[] }) {
  const { locale } = useLocale()
  const [open, setOpen] = useState<string | null>(null)
  return (
    <span className={css.sources}>
      {groupCitations(sources).map((g, gi) => {
        const first = g.cites[0] as Citation
        if (g.cites.length === 1)
          return <SourceChip key={first.ref ?? `${g.label}:${gi}`} t={t} c={first} year={year} />
        const slips = g.cites.filter(isPayslip).length
        const others = g.cites.filter((c) => !isPayslip(c))
        const unfolded = open === g.label
        return (
          <span key={g.label} className={css.sources}>
            {slips > 0 && (
              <Link to={payrollPath(year)} className={css.ev} data-testid="tax-sheet-payslips">
                {g.label} · {plural(t, locale, 'sheet.payslips', slips)}
              </Link>
            )}
            {others.length === 1 && <SourceChip t={t} c={others[0] as Citation} year={year} />}
            {others.length > 1 && (
              <button
                type="button"
                className={css.ev}
                aria-expanded={unfolded}
                onClick={() => setOpen(unfolded ? null : g.label)}
              >
                {g.label} · {others.length}
              </button>
            )}
            {others.length > 1 &&
              unfolded &&
              others.map((c, i) => (
                <SourceChip
                  key={c.ref ?? i}
                  t={t}
                  year={year}
                  c={{ ...c, label: `${evidenceLabel(t, refParts(c.ref)[0])} ${i + 1}` }}
                />
              ))}
          </span>
        )
      })}
    </span>
  )
}

function SourceChip({ t, c, year }: { t: T; c: Citation; year: number }) {
  const [kind, id] = refParts(c.ref)
  // The only "source" citation is the calendar (working days).
  const text = c.kind === CitationKind.SOURCE ? t('source.workdays') : c.label
  if (c.ref && evidenceHref(kind, id, year)) {
    return (
      <EvidenceLink kind={kind} id={id} year={year} className={css.ev}>
        {text}
      </EvidenceLink>
    )
  }
  return !c.ref && c.url ? (
    <span className={css.ev}>
      <LawLink href={c.url}>{text}</LawLink>
    </span>
  ) : (
    <span className={css.ev}>{text}</span>
  )
}

// ---- проверки ----

const checksSchema = { open: param.open(), all: param.flag() }

const SEVERITY_TONE: Record<number, ChipTone> = {
  [Severity.ACTION]: 'danger',
  [Severity.WARN]: 'warn',
  [Severity.HINT]: 'info',
  [Severity.INFO]: 'neutral',
}

// The rules' findings of the year (the open ones, or all with ?all=1) with what to do about them,
// then the cards of the year's country pack (DE: the small checks, §9.64). A link to one finding
// (?open=tax_finding:<id>) marks it and scrolls it into view.
function ChecksTab({ t, ov }: { t: T; ov: TaxOverview }) {
  const year = ov.year?.year ?? 0
  const pack = useTaxPack()
  const [p, set] = useUrlState(checksSchema)
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateTax()
  const q = useQuery(TaxService.method.listTaxFindings, { year, ...(p.all ? { all: true } : {}) })
  const evaluate = useMutation(TaxService.method.evaluateTaxYear, { onSettled: () => invalidate() })
  const update = useMutation(TaxService.method.updateTaxFinding, { onSettled: () => invalidate() })
  const list = q.data?.findings ?? []
  const openId = p.open?.kind === 'tax_finding' ? p.open.id : null
  return (
    <div className={css.stack}>
      <section data-testid="tax-checks-findings" aria-labelledby="tax-findings-title">
        <div className={css.toolbar}>
          <h2 id="tax-findings-title" className={css.h2}>
            {t('findings.title')}
          </h2>
          <span className={css.grow} />
          <Switch
            isSelected={p.all}
            onChange={(all) => set({ all })}
            data-testid="tax-findings-all"
          >
            {t('findings.showAll')}
          </Switch>
          <Button
            isDisabled={evaluate.isPending}
            data-testid="tax-evaluate"
            onPress={() => evaluate.mutate({ year })}
          >
            <Icon name="refresh" size={16} />
            {evaluate.isPending ? t('findings.evaluating') : t('findings.evaluate')}
          </Button>
        </div>
        {evaluate.data?.evaluation && (
          <p className={css.muted} data-testid="tax-evaluated">
            {t('findings.evaluated', {
              created: evaluate.data.evaluation.created,
              updated: evaluate.data.evaluation.updated,
              resolved: evaluate.data.evaluation.resolved,
            })}
          </p>
        )}
        {(evaluate.isError || update.isError) && (
          <p className={css.error} role="alert">
            {t('findings.failed', { reason: errorText(evaluate.error ?? update.error) })}
          </p>
        )}
        {q.isPending ? (
          <Skeleton rows={4} label={t('load.loading')} />
        ) : q.isError ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : list.length === 0 ? (
          <p className={css.empty} data-testid="tax-findings-empty">
            {t('findings.empty')}
          </p>
        ) : (
          <ul className={css.findings}>
            {list.map((f) => (
              <FindingCard
                key={f.id}
                t={t}
                f={f}
                year={year}
                open={f.id === openId}
                chip={formChip(pack, f.form)}
                busy={update.isPending}
                onStatus={(status) => update.mutate({ id: f.id, status })}
              />
            ))}
          </ul>
        )}
      </section>
      <PackCards pack={pack} slot="declaration.checks" ov={ov} />
    </div>
  )
}

function FindingCard({
  t,
  f,
  year,
  open,
  chip,
  busy,
  onStatus,
}: {
  t: T
  f: TaxFinding
  year: number
  open: boolean
  // The finding's form as its chip shows it (a pack's short name, else the form's key).
  chip: string
  busy: boolean
  onStatus: (s: UpdateTaxFindingRequestStatus) => void
}) {
  const { fmt } = useLocale()
  const ref = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (open) ref.current?.scrollIntoView?.({ block: 'center' })
  }, [open])
  const dismissed = f.status === TaxFindingStatus.DISMISSED
  const resolved = f.status === TaxFindingStatus.RESOLVED
  return (
    <li
      ref={ref}
      className={css.finding}
      data-open={open ? '' : undefined}
      data-dim={dismissed || resolved ? '' : undefined}
      aria-current={open ? 'true' : undefined}
      data-testid="tax-finding"
      data-rule={f.ruleId}
    >
      <div className={css.findingHead}>
        {f.deadline ? (
          <Chip tone="danger">{t('findings.until', { date: fmt.date(f.deadline) })}</Chip>
        ) : (
          <Chip tone={SEVERITY_TONE[f.severity] ?? 'neutral'}>{chip}</Chip>
        )}
        <span className={css.findingTitle}>{f.title}</span>
        {num(f.effect) > 0 && (
          <span className={css.effect}>
            ≈ <Amount value={amt(f.effect)} />
          </span>
        )}
      </div>
      <p className={css.findingDetail}>{f.detail}</p>
      <div className={css.findingMeta}>
        <Chip title={f.ruleVersion}>{f.ruleId}</Chip>
        {f.visibility === Visibility.PRIVATE && <Chip tone="private">{t('findings.private')}</Chip>}
        {dismissed && <Chip>{t('findings.dismissed')}</Chip>}
        {resolved && <Chip tone="ok">{t('findings.resolved')}</Chip>}
        <FindingCitations t={t} cites={f.citations} year={year} />
      </div>
      {!resolved && (
        <div className={css.findingActions}>
          {dismissed ? (
            <Button
              size="sm"
              isDisabled={busy}
              data-testid="tax-finding-reopen"
              onPress={() => onStatus(UpdateTaxFindingRequestStatus.OPEN)}
            >
              {t('findings.reopen')}
            </Button>
          ) : (
            <Button
              size="sm"
              variant="ghost"
              isDisabled={busy}
              data-testid="tax-finding-dismiss"
              onPress={() => onStatus(UpdateTaxFindingRequestStatus.DISMISSED)}
            >
              {t('findings.dismiss')}
            </Button>
          )}
        </div>
      )}
    </li>
  )
}
