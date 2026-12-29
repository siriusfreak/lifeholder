import { type Ref, useMemo, useState } from 'react'
import type { GetDocumentFacetsResponse } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import {
  FilterBar,
  FilterChip,
  FilterChips,
  FilterSearch,
  type Option,
  OptionList,
} from '../../ui/FilterBar.tsx'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { normalizeMoneyInput } from '../../ui/kit/money.ts'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import css from './documents.module.css'
import { messages } from './i18n.ts'
import type { DocParams } from './params.ts'
import {
  DOC_TYPES,
  type DocType,
  SOURCES,
  type SourceName,
  TAX_CATEGORIES,
  typeKey,
  type VisName,
} from './view.ts'

// The one filter bar of the documents list (papers/documents-list.html .fbar): search, the
// document-date period, then chips for type, sender, source, amount, tax category and access;
// «Сбросить» and help at the end.
export function DocFilters({
  dp,
  facets,
  searchRef,
  helpOpen,
  onHelpOpen,
}: {
  dp: DocParams
  facets: GetDocumentFacetsResponse | undefined
  searchRef: Ref<HTMLInputElement>
  helpOpen: boolean
  onHelpOpen: (open: boolean) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const counts = useMemo(
    () => new Map((facets?.types ?? []).map((f) => [f.value, f.count])),
    [facets],
  )
  const typeOptions = useMemo<Option<DocType>[]>(
    () =>
      DOC_TYPES.map((v) => ({
        value: v,
        label: t(typeKey(v)),
        hint: counts.has(v) ? String(counts.get(v)) : undefined,
      })),
    [t, counts],
  )
  const merchantOptions = useMemo<Option<string>[]>(
    () =>
      (facets?.merchants ?? []).map((m) => ({
        value: m.value,
        label: m.value,
        hint: String(m.count),
      })),
    [facets],
  )
  const taxOptions = useMemo<Option<string>[]>(() => {
    const n = new Map((facets?.taxCategories ?? []).map((f) => [f.value, f.count]))
    return [
      { value: 'relevant', label: t('filter.taxRelevant') },
      ...TAX_CATEGORIES.map((c) => ({
        value: c,
        label: c.replaceAll('_', ' '),
        hint: n.has(c) ? String(n.get(c)) : undefined,
      })),
    ]
  }, [facets, t])
  const sourceOptions = useMemo<Option<SourceName>[]>(
    () => SOURCES.map((v) => ({ value: v, label: t(`source.${v}`) })),
    [t],
  )
  const visOptions = useMemo<Option<VisName>[]>(
    () => [
      { value: 'private', label: t('visibility.private') },
      { value: 'household', label: t('visibility.household') },
    ],
    [t],
  )
  const amountLabel = dp.amount
    ? [
        dp.amount.min ? fmt.money(dp.amount.min) : '…',
        dp.amount.max ? fmt.money(dp.amount.max) : '…',
      ].join(' – ')
    : undefined

  return (
    <FilterBar
      label={t('filter.bar')}
      testId="documents-filters"
      activeCount={dp.activeCount}
      onReset={dp.reset}
      help={
        <HelpPopover
          title={t('help.title')}
          testId="documents-help"
          open={helpOpen}
          onOpenChange={onHelpOpen}
          shortcuts={[
            { keys: ['/'], label: t('help.search') },
            { keys: ['j', 'k'], label: t('help.move') },
            { keys: ['Enter'], label: t('help.open') },
            { keys: ['Esc'], label: t('help.back') },
          ]}
        >
          {t('help.text')}
        </HelpPopover>
      }
    >
      <FilterSearch
        ref={searchRef}
        value={dp.q}
        onChange={dp.setQ}
        placeholder={t('filter.search')}
        testId="documents-search"
      />
      <PeriodPicker
        value={dp.period}
        onChange={dp.setPeriod}
        label={t('filter.period')}
        testId="documents-period"
      />
      <FilterChips>
        <FilterChip
          label={t('filter.type')}
          valueLabel={dp.type ? t('filter.typeValue', { name: t(typeKey(dp.type)) }) : undefined}
          testId="filter-type"
          onClear={() => dp.setChip('type', undefined)}
        >
          {(close) => (
            <OptionList
              options={typeOptions}
              value={dp.type}
              anyLabel={t('filter.typeAny')}
              testIdPrefix="type-option"
              onPick={(v) => {
                dp.setChip('type', v)
                close()
              }}
            />
          )}
        </FilterChip>
        <FilterChip
          label={t('filter.merchant')}
          valueLabel={dp.merchant ? t('filter.merchantValue', { name: dp.merchant }) : undefined}
          testId="filter-merchant"
          onClear={() => dp.setChip('merchant', undefined)}
        >
          {(close) => (
            <OptionList
              options={merchantOptions}
              value={dp.merchant}
              anyLabel={t('filter.merchantAny')}
              searchable
              testIdPrefix="merchant-option"
              onPick={(v) => {
                dp.setChip('merchant', v)
                close()
              }}
            />
          )}
        </FilterChip>
        <FilterChip
          label={t('filter.source')}
          valueLabel={
            dp.source ? t('filter.sourceValue', { name: t(`source.${dp.source}`) }) : undefined
          }
          testId="filter-source"
          onClear={() => dp.setChip('source', undefined)}
        >
          {(close) => (
            <OptionList
              options={sourceOptions}
              value={dp.source}
              anyLabel={t('filter.sourceAny')}
              testIdPrefix="source-option"
              onPick={(v) => {
                dp.setChip('source', v)
                close()
              }}
            />
          )}
        </FilterChip>
        <FilterChip
          label={t('filter.amount')}
          valueLabel={amountLabel ? t('filter.amountValue', { range: amountLabel }) : undefined}
          testId="filter-amount"
          onClear={() => dp.setChip('amount', undefined)}
        >
          {(close) => (
            <AmountForm
              min={dp.amount?.min}
              max={dp.amount?.max}
              onApply={(v) => {
                dp.setChip('amount', v)
                close()
              }}
            />
          )}
        </FilterChip>
        <FilterChip
          label={t('filter.tax')}
          valueLabel={
            dp.tax
              ? t('filter.taxValue', {
                  name:
                    dp.tax === 'relevant' ? t('filter.taxRelevant') : dp.tax.replaceAll('_', ' '),
                })
              : undefined
          }
          testId="filter-tax"
          onClear={() => dp.setChip('tax', undefined)}
        >
          {(close) => (
            <OptionList
              options={taxOptions}
              value={dp.tax}
              anyLabel={t('filter.taxAny')}
              testIdPrefix="tax-option"
              onPick={(v) => {
                dp.setChip('tax', v)
                close()
              }}
            />
          )}
        </FilterChip>
        <FilterChip
          label={t('filter.visibility')}
          valueLabel={
            dp.visibility
              ? t('filter.visibilityValue', { name: t(`visibility.${dp.visibility}`) })
              : undefined
          }
          testId="filter-visibility"
          align="end"
          onClear={() => dp.setChip('vis', undefined)}
        >
          {(close) => (
            <OptionList
              options={visOptions}
              value={dp.visibility}
              anyLabel={t('filter.visibilityAny')}
              testIdPrefix="vis-option"
              onPick={(v) => {
                dp.setChip('vis', v)
                close()
              }}
            />
          )}
        </FilterChip>
      </FilterChips>
    </FilterBar>
  )
}

const DEC = /^-?\d{1,12}([.,]\d{1,2})?$/

function AmountForm({
  min,
  max,
  onApply,
}: {
  min: string | undefined
  max: string | undefined
  onApply: (v: string | undefined) => void
}) {
  const t = useT(messages)
  const [lo, setLo] = useState(min ?? '')
  const [hi, setHi] = useState(max ?? '')
  const norm = (s: string) => normalizeMoneyInput(s)
  const valid = (s: string) => s.trim() === '' || DEC.test(s.trim())
  const ok = valid(lo) && valid(hi)
  // Not a <form>: a popover inside the filter bar's fieldset, applied by the button or Enter.
  const apply = () => {
    if (!ok) return
    const a = norm(lo)
    const b = norm(hi)
    onApply(a || b ? `${a}..${b}` : undefined)
  }
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: Enter in either field applies, like a form.
    <div
      className={css.amountForm}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.preventDefault()
          apply()
        }
      }}
    >
      <label className="field">
        {t('filter.amountMin')}
        <input
          className="fld"
          inputMode="decimal"
          value={lo}
          data-testid="amount-min"
          aria-invalid={!valid(lo)}
          onChange={(e) => setLo(e.target.value)}
        />
      </label>
      <label className="field">
        {t('filter.amountMax')}
        <input
          className="fld"
          inputMode="decimal"
          value={hi}
          data-testid="amount-max"
          aria-invalid={!valid(hi)}
          onChange={(e) => setHi(e.target.value)}
        />
      </label>
      <button
        type="button"
        className="btn pri"
        disabled={!ok}
        data-testid="amount-apply"
        onClick={apply}
      >
        {t('filter.amountApply')}
      </button>
    </div>
  )
}
