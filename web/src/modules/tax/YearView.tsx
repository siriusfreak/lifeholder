import type { MessageInitShape } from '@bufbuild/protobuf'
import { protoCamelCase } from '@bufbuild/protobuf/reflect'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import type { Control, FieldErrors, FieldPath } from 'react-hook-form'
import { Navigate } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  CheckCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  type CatalogueChoice,
  type Deadline,
  type TaxOverview,
  type TaxPerson,
  UpdateTaxPersonRequestSchema,
  UpdateTaxYearRequestSchema,
  YearStatus,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import type { Formatters } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SectionTabs } from '../../ui/kit/SectionTabs.tsx'
import { type Catalogue, useCatalogue } from './catalogue.tsx'
import { messages } from './i18n.ts'
import { PackSection, packSections, useTaxPack } from './packSlot.tsx'
import { LawLink } from './parts.tsx'
import { SECTIONS, taxPath, type YearSection } from './paths.ts'
import { TaxService, useInvalidateTax } from './rpc.ts'
import type { T } from './shared.tsx'
import css from './tax.module.css'
import UnitFactsCard from './UnitFactsCard.tsx'

// «Налоги → Год»: параметры (the year's settings and the persons, each changed in a FormDrawer
// built from the catalogue's choices, the deadlines and every parameter with its source), then
// the sections the year's country pack adds (DE: Bescheid, the notices against the return with
// the Einspruch draft, and симулятор: assessment, Steuerklassen, Günstigerprüfung).
export default function YearView({
  t,
  ov,
  section,
}: {
  t: T
  ov: TaxOverview
  section: YearSection
}) {
  const year = ov.year?.year ?? 0
  const cat = useCatalogue()
  const pack = useTaxPack()
  const own = packSections('year', pack ? [pack] : [])
  // A section of another country's pack (an old link): the year's parameters.
  if (section !== 'params' && !own.includes(section)) {
    return <Navigate replace to={taxPath(year, 'year', 'params')} />
  }
  return (
    <>
      <div className={css.subTabs}>
        <SectionTabs
          size="sm"
          label={t('tab.year')}
          items={cat.sections('year', [...SECTIONS.year, ...own]).map(({ key: x, label }) => ({
            id: x,
            label,
            to: taxPath(year, 'year', x),
            current: x === section,
            testId: `tax-section-${x}`,
          }))}
        />
      </div>
      {section === 'params' ? (
        <ParamsTab t={t} ov={ov} />
      ) : (
        <PackSection pack={pack} page="year" section={section} ov={ov} />
      )}
    </>
  )
}

// ---- параметры ----

const STATUS_KEY: Record<number, 'open' | 'filed' | 'assessed' | 'final'> = {
  [YearStatus.OPEN]: 'open',
  [YearStatus.FILED]: 'filed',
  [YearStatus.ASSESSED]: 'assessed',
  [YearStatus.FINAL]: 'final',
}

const paramsSchema = { edit: param.string({ max: 64 }) }

// The value of a choice the year or a person holds (its choices by key), else the choice's
// default; "" = none.
function chosen(choices: Readonly<Record<string, string>> | undefined, c: CatalogueChoice): string {
  return choices?.[c.key] || c.defaultKey
}

// A choice's value in the reader's words: the option's label, the key of an option the catalogue
// does not list, or «—» for none.
function optionLabel(t: T, cat: Catalogue, c: CatalogueChoice, key: string): string {
  if (!key) return t('persons.unknown')
  return cat.option(c, key)?.label || key
}

function ParamsTab({ t, ov }: { t: T; ov: TaxOverview }) {
  const [p, set] = useUrlState(paramsSchema)
  const cat = useCatalogue()
  const year = ov.year?.year ?? 0
  const y = ov.year
  const person = ov.persons.find((x) => x.userId === p.edit)
  const close = () => set({ edit: '' })
  return (
    <div className={css.cols}>
      <ParamsList t={t} year={year} />
      <div className={css.stack}>
        <section data-testid="tax-year-settings">
          <Card
            title={t('settings.title', { year })}
            actions={
              <Button
                size="sm"
                variant="ghost"
                data-testid="tax-year-edit"
                onPress={() => set({ edit: 'year' })}
              >
                {t('params.edit')}
              </Button>
            }
          >
            <dl className={css.kv}>
              {cat.choices('year').map((c) => (
                <div key={c.key}>
                  <dt lang={c.labelLang || undefined}>{c.label}</dt>
                  <dd data-testid={`tax-year-choice-${c.key}`}>
                    {optionLabel(t, cat, c, chosen(y?.choices, c))}
                  </dd>
                </div>
              ))}
              <div>
                <dt>{t('settings.status')}</dt>
                <dd>{t(`yearStatus.${STATUS_KEY[y?.status ?? 0] ?? 'open'}`)}</dd>
              </div>
              <div>
                <dt>{t('params.advisor')}</dt>
                <dd data-testid="tax-advisor">
                  {y?.withAdvisor ? t('params.yes') : t('params.no')}
                </dd>
              </div>
            </dl>
            <h3 className={css.h3}>{t('deadlines.title')}</h3>
            <Deadlines deadlines={ov.deadlines} />
          </Card>
        </section>
        <section data-testid="tax-persons">
          <Card title={`${t('persons.title')} · ${year}`} padding="none">
            <ul className={css.persons}>
              {ov.persons.map((x) => (
                <PersonRow key={x.userId} t={t} p={x} onEdit={() => set({ edit: x.userId })} />
              ))}
            </ul>
          </Card>
        </section>
        <UnitFactsCard year={year} />
      </div>
      <YearForm t={t} ov={ov} open={p.edit === 'year'} onClose={close} />
      <PersonForm t={t} year={year} p={person} open={person !== undefined} onClose={close} />
    </div>
  )
}

// The year's deadlines, each named by the catalogue's deadline kind.
function Deadlines({ deadlines }: { deadlines: readonly Deadline[] }) {
  const { fmt } = useLocale()
  const cat = useCatalogue()
  return (
    <dl className={css.kv} data-testid="tax-deadlines">
      {deadlines.map((d) => (
        <div key={d.kindKey}>
          <dt>{cat.entry(cat.data?.deadlineKinds, d.kindKey)?.label ?? d.kindKey}</dt>
          <dd className={css.numCell}>
            {d.source?.url ? (
              <LawLink href={d.source.url}>{fmt.date(d.due)}</LawLink>
            ) : (
              fmt.date(d.due)
            )}
          </dd>
        </div>
      ))}
    </dl>
  )
}

// A person's line under their name: each person choice that holds something other than its
// default («Steuerklasse: IV»), the commute and whether they are employed.
function personLine(t: T, cat: Catalogue, p: TaxPerson): string {
  const parts: string[] = []
  for (const c of cat.choices('person')) {
    const v = p.choices[c.key] ?? ''
    if (v !== '' && v !== c.defaultKey) parts.push(`${c.label}: ${optionLabel(t, cat, c, v)}`)
  }
  if (p.commuteKm !== undefined) parts.push(t('params.km', { n: p.commuteKm }))
  if (!p.employed) parts.push(t('params.notEmployed'))
  return parts.join(' · ')
}

function PersonRow({ t, p, onEdit }: { t: T; p: TaxPerson; onEdit: () => void }) {
  const cat = useCatalogue()
  const name = p.displayName || (p.isMe ? t('persons.me') : t('who.spouse'))
  return (
    <li className={css.personRow} data-testid="tax-person">
      <div className={css.grow}>
        <div className={css.rowTitle}>
          {name}
          {p.isMe && <span className={css.muted}> · {t('persons.me')}</span>}
        </div>
        <div className={css.rowSub}>{personLine(t, cat, p)}</div>
      </div>
      <Button size="sm" variant="ghost" data-testid="tax-person-edit" onPress={onEdit}>
        {t('params.edit')}
      </Button>
    </li>
  )
}

// NONE stands for "no value" in a choice without a default (a select needs an id); no option key
// has its shape.
const NONE = '-'

// The form's value of a choice and the request's: NONE for none.
const formValue = (c: CatalogueChoice, v: string) => (v === '' && !c.defaultKey ? NONE : v)
const requestValue = (c: CatalogueChoice, v: string) => (v === NONE && !c.defaultKey ? '' : v)

// The values a form of choices holds: every choice under choices.<key>.
type ChoiceValues = { choices: Record<string, string> }

// The error of the choice key, under choices.<key> as its select reads it. The form's own check of
// the map names it so; a refusal of the server names it by field names ("choices.tax_class"),
// which reach the form camel-cased ("choices.taxClass").
function choiceErrors<V extends ChoiceValues>(errors: FieldErrors<V>, key: string): FieldErrors<V> {
  const all = errors.choices as Readonly<Record<string, unknown>> | undefined
  const e = all?.[key] ?? all?.[protoCamelCase(key)]
  return (e ? { choices: { [key]: e } } : {}) as FieldErrors<V>
}

// The selects of a scope's choices, in the catalogue's order, each with its options' hints.
function ChoiceSelects<V extends ChoiceValues>({
  t,
  choices,
  control,
  errors,
  values,
}: {
  t: T
  choices: readonly CatalogueChoice[]
  control: Control<V>
  errors: FieldErrors<V>
  values: Record<string, string>
}) {
  return (
    <>
      {choices.map((c) => {
        const hint = c.options.find((o) => o.key === values[c.key])?.hint
        return (
          <SelectCtl
            key={c.key}
            control={control}
            name={`choices.${c.key}` as FieldPath<V>}
            label={c.label}
            errors={choiceErrors(errors, c.key)}
            {...(hint ? { description: hint } : {})}
            options={[
              ...(c.defaultKey ? [] : [{ id: NONE, label: t('persons.unknown') }]),
              ...c.options.map((o) => ({ id: o.key, label: o.label })),
            ]}
          />
        )
      })}
    </>
  )
}

interface YearValues extends ChoiceValues {
  status: YearStatus
  withAdvisor: boolean
}

function YearForm({
  t,
  ov,
  open,
  onClose,
}: {
  t: T
  ov: TaxOverview
  open: boolean
  onClose: () => void
}) {
  const invalidate = useInvalidateTax()
  const cat = useCatalogue()
  const save = useMutation(TaxService.method.updateTaxYear)
  const year = ov.year?.year ?? 0
  const choices = cat.choices('year')
  const f = useObligationForm({
    open,
    initial: (): YearValues => ({
      choices: Object.fromEntries(
        choices.map((c) => [c.key, formValue(c, chosen(ov.year?.choices, c))]),
      ),
      status: ov.year?.status || YearStatus.OPEN,
      withAdvisor: ov.year?.withAdvisor ?? false,
    }),
    schema: UpdateTaxYearRequestSchema,
    toRequest: (v: YearValues): MessageInitShape<typeof UpdateTaxYearRequestSchema> => ({
      year,
      choices: Object.fromEntries(
        choices.map((c) => [c.key, requestValue(c, v.choices[c.key] ?? '')]),
      ),
      status: v.status,
      withAdvisor: v.withAdvisor,
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: messages,
  })
  const { control, watch } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('nav.title')}
      icon="calendar"
      title={t('settings.title', { year })}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('items.save')}
      error={f.error}
      testId="tax-year-form"
    >
      <ChoiceSelects
        t={t}
        choices={choices}
        control={control}
        errors={f.errors}
        values={watch('choices')}
      />
      <SelectCtl
        control={control}
        name="status"
        label={t('settings.status')}
        errors={f.errors}
        options={[YearStatus.OPEN, YearStatus.FILED, YearStatus.ASSESSED, YearStatus.FINAL].map(
          (x) => ({
            id: x,
            label: t(`yearStatus.${STATUS_KEY[x] ?? 'open'}`),
          }),
        )}
      />
      <CheckCtl control={control} name="withAdvisor" label={t('settings.advisor')} />
    </FormDrawer>
  )
}

interface PersonValues extends ChoiceValues {
  commuteKm: string
  employed: boolean
}

function PersonForm({
  t,
  year,
  p,
  open,
  onClose,
}: {
  t: T
  year: number
  p: TaxPerson | undefined
  open: boolean
  onClose: () => void
}) {
  const invalidate = useInvalidateTax()
  const cat = useCatalogue()
  const save = useMutation(TaxService.method.updateTaxPerson)
  const choices = cat.choices('person')
  const f = useObligationForm({
    open,
    deps: [p?.userId],
    initial: (): PersonValues => ({
      choices: Object.fromEntries(choices.map((c) => [c.key, formValue(c, chosen(p?.choices, c))])),
      commuteKm: p?.commuteKm !== undefined ? String(p.commuteKm) : '',
      employed: p?.employed ?? true,
    }),
    schema: UpdateTaxPersonRequestSchema,
    toRequest: (v: PersonValues): MessageInitShape<typeof UpdateTaxPersonRequestSchema> => {
      const km = v.commuteKm.trim()
      return {
        year,
        userId: p?.userId ?? '',
        choices: Object.fromEntries(
          choices.map((c) => [c.key, requestValue(c, v.choices[c.key] ?? '')]),
        ),
        employed: v.employed,
        ...(km !== '' ? { commuteKm: /^\d+$/.test(km) ? Number(km) : -1 } : {}),
      }
    },
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: messages,
  })
  const { control, watch } = f.form
  const name = p ? p.displayName || (p.isMe ? t('persons.me') : t('who.spouse')) : ''
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('persons.title')}
      icon="user"
      title={`${name} · ${year}`}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('items.save')}
      error={f.error}
      testId="tax-person-form"
    >
      <ChoiceSelects
        t={t}
        choices={choices}
        control={control}
        errors={f.errors}
        values={watch('choices')}
      />
      <TextCtl
        control={control}
        name="commuteKm"
        label={t('persons.km')}
        errors={f.errors}
        optional
        inputMode="numeric"
      />
      <CheckCtl control={control} name="employed" label={t('persons.employed')} />
    </FormDrawer>
  )
}

function ParamsList({ t, year }: { t: T; year: number }) {
  const { fmt } = useLocale()
  const cat = useCatalogue()
  const q = useQuery(TaxService.method.listTaxParams, { year })
  const params = q.data?.params
  return (
    <section data-testid="tax-params">
      <Card
        title={t('params.title', { year })}
        padding="none"
        {...(params
          ? {
              actions: (
                <span className={css.muted}>
                  {t('params.version', { version: params.version })}
                </span>
              ),
            }
          : {})}
      >
        {q.isPending ? (
          <Skeleton rows={6} label={t('load.loading')} />
        ) : q.isError ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <ul className={css.paramList}>
            {(params?.params ?? []).map((x) => {
              const e = cat.param(x.key)
              return (
                <li key={x.key} className={css.param} data-testid="tax-param">
                  <div className={css.grow}>
                    <div lang={e?.labelLang || undefined}>{e?.label || x.key}</div>
                    <div className={css.rowSub}>
                      {x.source?.url ? (
                        <LawLink href={x.source.url}>{x.source.label}</LawLink>
                      ) : (
                        x.source?.label
                      )}{' '}
                      <Chip tone={x.source?.verified ? 'ok' : 'warn'}>
                        {x.source?.verified ? t('params.verified') : t('params.unverified')}
                      </Chip>
                    </div>
                  </div>
                  <span className={css.paramValue}>{paramValue(t, fmt, x.unit, x.value)}</span>
                </li>
              )
            })}
          </ul>
        )}
      </Card>
    </section>
  )
}

// A parameter's value with its unit in the UI language (units: EUR, EUR/km, EUR/day, EUR/night,
// rate, percent, factor, days, months).
function paramValue(t: T, fmt: Formatters, unit: string, value: string): string {
  const n = Number(value)
  switch (unit) {
    case 'rate':
      return `${fmt.number(n * 100)} %`
    case 'percent':
      return `${fmt.number(n)} %`
    case 'factor':
      return fmt.number(n)
    case 'days':
      return t('params.unit.days', { n: fmt.number(n) })
    case 'months':
      return t('params.unit.months', { n: fmt.number(n) })
    case 'EUR/km':
      return t('params.unit.perKm', { amount: fmt.money(value) })
    case 'EUR/day':
      return t('params.unit.perDay', { amount: fmt.money(value) })
    case 'EUR/night':
      return t('params.unit.perNight', { amount: fmt.money(value) })
    default:
      return fmt.money(value)
  }
}
