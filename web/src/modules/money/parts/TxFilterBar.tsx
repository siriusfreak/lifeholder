import { useQuery } from '@connectrpc/connect-query'
import { type Ref, useMemo } from 'react'
import { useNavigate } from 'react-router'
import { type Density, useDensity } from '../../../app/density.tsx'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import type { Account } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { ViewModule } from '../../../gen/lifeholder/finance/v1/views_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import {
  FilterBar,
  FilterChip,
  FilterChips,
  FilterMenu,
  FilterSearch,
  type Option,
  OptionList,
} from '../../../ui/FilterBar.tsx'
import { HelpPopover } from '../../../ui/HelpPopover.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Kbd } from '../../../ui/kit/Kbd.tsx'
import { MenuButton, MenuItem, MenuSeparator } from '../../../ui/kit/Menu.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { PeriodPicker } from '../../../ui/PeriodPicker.tsx'
import { TAX_TAGS, type TaxTag } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import { tabPath } from '../links.ts'
import { SavedViewService } from '../queries.ts'
import { accountShort, type Categories } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import type { TxParams } from '../useTxParams.ts'
import s from './TxFilterBar.module.css'

// The filter bar of «Транзакции» (money/money-transactions.html .fbar): the month stepper, search
// (/ focuses it), account, category and tax tag menus as chips, the saved views, and the density
// toggle at the end. Where the page is narrow (a drawer docked beside it) the unset chips give way
// to one «＋ Фильтры» menu and the search shrinks, so the bar keeps to two rows
// (TxFilterBar.stories.tsx). Every value lives in the URL (useTxParams).
export function TxFilterBar({
  tp,
  cats,
  accounts,
  searchRef,
  helpOpen,
  onHelpOpen,
}: {
  tp: TxParams
  cats: Categories
  accounts: readonly Account[]
  searchRef: Ref<HTMLInputElement>
  helpOpen: boolean
  onHelpOpen: (open: boolean) => void
}) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { density, setDensity } = useDensity()
  const accountOptions = useMemo<Option<string>[]>(
    () =>
      accounts.map((a) => ({
        value: a.id,
        label: a.name,
        hint: a.iban ? accountShort(a) : undefined,
      })),
    [accounts],
  )
  const categoryOptions = useMemo<Option<string>[]>(() => {
    const out: Option<string>[] = []
    for (const p of cats.list.filter((c) => !c.parent)) {
      out.push({ value: p.key, label: cats.name(p.key), hint: p.name_de })
      for (const c of cats.list.filter((x) => x.parent === p.key)) {
        out.push({
          value: c.key,
          label: cats.name(c.key).split(' · ').pop() ?? c.key,
          hint: c.name_de,
          depth: 1,
        })
      }
    }
    return out
  }, [cats])
  const tagOptions = useMemo<Option<TaxTag>[]>(
    () => TAX_TAGS.map((tag) => ({ value: tag, label: tm(`tag.${tag}`) })),
    [tm],
  )
  const account = accounts.find((a) => a.id === tp.account)
  const accountList = (close: () => void) => (
    <OptionList
      options={accountOptions}
      value={tp.account}
      anyLabel={tm('filter.accountAll')}
      testIdPrefix="account-option"
      onPick={(v) => {
        tp.setFilter('account', v)
        close()
      }}
    />
  )
  const categoryList = (close: () => void) => (
    <OptionList
      options={categoryOptions}
      value={tp.category}
      anyLabel={tm('filter.categoryAny')}
      searchable
      testIdPrefix="category-option"
      onPick={(v) => {
        tp.setFilter('category', v)
        close()
      }}
    />
  )
  const tagList = (close: () => void) => (
    <OptionList
      options={tagOptions}
      value={tp.tag}
      anyLabel={tm('filter.tagAny')}
      testIdPrefix="tag-option"
      onPick={(v) => {
        tp.setFilter('tag', v)
        close()
      }}
    />
  )

  return (
    <div className={s.bar}>
      <FilterBar
        label={tm('filter.label')}
        testId="money-filters"
        activeCount={tp.activeCount}
        onReset={tp.reset}
        end={
          <>
            <SavedViews />
            <span className={s.density}>
              <SegmentedControl<Density>
                label={t('density.label')}
                size="sm"
                value={density}
                onChange={setDensity}
                options={[
                  { value: 'comfortable', label: t('density.comfortable') },
                  { value: 'compact', label: t('density.compact') },
                ]}
              />
            </span>
          </>
        }
        help={
          <HelpPopover
            title={tm('how.title')}
            testId="money-help"
            open={helpOpen}
            onOpenChange={onHelpOpen}
            shortcuts={[
              { keys: ['/'], label: tm('help.shortcuts.search') },
              { keys: ['j', 'k'], label: tm('help.shortcuts.move') },
              { keys: ['x'], label: t('hint.select') },
              { keys: ['Enter'], label: tm('help.shortcuts.open') },
              { keys: ['Esc'], label: tm('help.shortcuts.close') },
              { keys: ['[', ']'], label: tm('help.shortcuts.period') },
              { keys: ['⌘/Ctrl', 'Enter'], label: tm('help.shortcuts.save') },
              { keys: ['g', 't/b/r/a/c'], label: tm('help.shortcuts.goto') },
            ]}
          >
            {tm('how.text')}
          </HelpPopover>
        }
      >
        <PeriodPicker value={tp.period} onChange={tp.setPeriod} />
        <span className={s.search} title={t('filter.searchKey')}>
          <FilterSearch
            ref={searchRef}
            value={tp.q ?? ''}
            onChange={tp.setQ}
            placeholder={tm('filter.search')}
            testId="filter-search"
          />
          {!tp.q && (
            <span className={s.searchKey} aria-hidden="true">
              <Kbd keys="/" />
            </span>
          )}
        </span>
        <span className={s.chips}>
          <FilterChips>
            <FilterChip
              label={tm('filter.account')}
              valueLabel={
                tp.account
                  ? tm('filter.accountValue', { name: account ? accountShort(account) : '…' })
                  : undefined
              }
              testId="filter-account"
              onClear={() => tp.setFilter('account', undefined)}
            >
              {accountList}
            </FilterChip>
            <FilterChip
              label={tm('filter.category')}
              valueLabel={
                tp.category
                  ? tm('filter.categoryValue', { name: cats.name(tp.category) })
                  : undefined
              }
              testId="filter-category"
              onClear={() => tp.setFilter('category', undefined)}
            >
              {categoryList}
            </FilterChip>
            <FilterChip
              label={tm('filter.tag')}
              valueLabel={tp.tag ? tm('filter.tagValue', { name: tm(`tag.${tp.tag}`) }) : undefined}
              testId="filter-tag"
              align="end"
              onClear={() => tp.setFilter('tag', undefined)}
            >
              {tagList}
            </FilterChip>
          </FilterChips>
        </span>
        <span className={s.more}>
          <FilterMenu
            testId="filter-more"
            onClear={tp.clearFilters}
            items={[
              {
                id: 'account',
                label: tm('filter.account'),
                value: account ? account.name : tp.account ? '…' : undefined,
                anyLabel: tm('filter.accountAll'),
                render: accountList,
              },
              {
                id: 'category',
                label: tm('filter.category'),
                value: tp.category ? cats.name(tp.category) : undefined,
                anyLabel: tm('filter.categoryAny'),
                render: categoryList,
              },
              {
                id: 'tag',
                label: tm('filter.tag'),
                value: tp.tag ? tm(`tag.${tp.tag}`) : undefined,
                anyLabel: tm('filter.tagAny'),
                render: tagList,
              },
            ]}
          />
        </span>
      </FilterBar>
    </div>
  )
}

// «Виды»: the caller's saved booking filters (SavedViewService); picking one opens it on the views
// page (its exact filter, totals and CSV), the last item manages them («⚙ Настроить» of the hub).
function SavedViews() {
  const t = useT(txMessages)
  const navigate = useNavigate()
  const { scope } = useScope()
  const q = useQuery(SavedViewService.method.listSavedViews, { module: ViewModule.BOOKINGS })
  const views = q.data?.views ?? []
  const go = (view?: string) => {
    const p = new URLSearchParams(scopeSearch(scope))
    if (view) p.set('view', view)
    const qs = p.toString()
    navigate(`${tabPath('views')}${qs ? `?${qs}` : ''}`)
  }
  return (
    <MenuButton
      label={t('filter.views')}
      size="sm"
      icon={<Icon name="filter" size={14} />}
      placement="bottom end"
      onAction={(key) => go(key === 'manage' ? undefined : String(key))}
    >
      {views.length === 0 ? (
        <MenuItem id="none" isDisabled>
          {t('filter.viewsNone')}
        </MenuItem>
      ) : (
        views.map((v) => (
          <MenuItem key={v.id} id={v.id} textValue={v.name}>
            {v.name}
          </MenuItem>
        ))
      )}
      <MenuSeparator />
      <MenuItem id="manage" icon={<Icon name="gear" size={14} />}>
        {t('filter.viewsManage')}
      </MenuItem>
    </MenuButton>
  )
}
