import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { svcKey } from '../../../api/rpcKeys.ts'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type SavedView,
  SavedViewService,
  ViewModule,
} from '../../../gen/lifeholder/finance/v1/views_pb.ts'
import { ReportService } from '../../../gen/lifeholder/reports/v1/reports_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { Drawer } from '../../../ui/Drawer.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { ConfirmDialog } from '../../../ui/kit/Dialog.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { TabPanel, Tabs } from '../../../ui/kit/Tabs.tsx'
import { Switch } from '../../../ui/kit/Toggle.tsx'
import { NoAutoCard } from '../catscope/NoAutoCard.tsx'
import { invalidateFinance } from '../keys.ts'
import { RulesPanel } from '../RulesTab.tsx'
import s from './ConfigureDrawer.module.css'
import { configureMessages } from './messages.ts'

const PARTS = ['rules', 'views', 'noauto', 'report'] as const
type Part = (typeof PARTS)[number]

// Деньги's «⚙ Настроить» (PLAN §3 Этап 3: rules and «Виды» leave the tabs) as a drawer over any
// money page, ?configure=<part>: the categorisation rules (a new one with its preview, the order,
// applying one to existing bookings, the category tree), the saved views (open, pin, delete), the
// merchants the categoriser never guesses for, and the monthly review reminder.
export default function ConfigureDrawer({ onClose }: { onClose: () => void }) {
  const t = useT(configureMessages)
  const id = useId()
  const [params, setParams] = useSearchParams()
  const raw = params.get('configure') ?? ''
  const part: Part = (PARTS as readonly string[]).includes(raw) ? (raw as Part) : 'rules'
  const pick = (p: Part) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        next.set('configure', p)
        return next
      },
      { replace: true },
    )
  return (
    <Drawer
      open
      onClose={onClose}
      labelledBy={`${id}-title`}
      width={560}
      mode="overlay"
      testId="money-configure"
      header={
        <h2 id={`${id}-title`} className={s.title}>
          {t('title')}
        </h2>
      }
    >
      <Tabs
        label={t('tabs.label')}
        size="sm"
        items={PARTS.map((p) => ({ id: p, label: t(`tab.${p}`) }))}
        selectedKey={part}
        onSelectionChange={pick}
      >
        <TabPanel id="rules">{part === 'rules' && <RulesPanel />}</TabPanel>
        <TabPanel id="views">{part === 'views' && <Views />}</TabPanel>
        <TabPanel id="noauto">{part === 'noauto' && <NoAutoCard />}</TabPanel>
        <TabPanel id="report">{part === 'report' && <Report />}</TabPanel>
      </Tabs>
    </Drawer>
  )
}

function viewHref(v: SavedView, search: string): string {
  const p = new URLSearchParams(search)
  if (v.module === ViewModule.DOCUMENTS) p.set('kind', 'documents')
  p.set('view', v.id)
  return `/money/views?${p}`
}

function Views() {
  const t = useT(configureMessages)
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const q = useQuery(SavedViewService.method.listSavedViews, {})
  const update = useMutation(SavedViewService.method.updateSavedView)
  const remove = useMutation(SavedViewService.method.deleteSavedView)
  const [deleting, setDeleting] = useState<SavedView | null>(null)
  const refresh = () => invalidateFinance(queryClient)
  const search = scopeSearch(scope)
  const views = q.data?.views ?? []
  return (
    <section className={s.part} data-testid="configure-views">
      <p className={s.hint}>{t('views.hint')}</p>
      {q.isPending ? (
        <Skeleton rows={3} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : views.length === 0 ? (
        <p className={s.hint}>{t('views.none')}</p>
      ) : (
        <ul className={s.list}>
          {views.map((v) => (
            <li key={v.id} className={s.row} data-testid="configure-view">
              <span className={s.name}>
                {v.pinned ? '★ ' : ''}
                {v.name}
                <Chip tone="neutral">
                  {v.module === ViewModule.DOCUMENTS ? t('views.documents') : t('views.bookings')}
                </Chip>
                {v.visibility === Visibility.HOUSEHOLD && (
                  <Chip tone="info">{t('views.shared')}</Chip>
                )}
              </span>
              <span className={s.actions}>
                <Link className="btn sm" to={viewHref(v, search)}>
                  {t('views.open')}
                </Link>
                {v.isMine && (
                  <>
                    <Button
                      size="sm"
                      variant="ghost"
                      data-testid="configure-view-pin"
                      isDisabled={update.isPending}
                      onPress={() =>
                        void update.mutateAsync({ id: v.id, pinned: !v.pinned }).finally(refresh)
                      }
                    >
                      {v.pinned ? t('views.unpin') : t('views.pin')}
                    </Button>
                    <Button
                      size="sm"
                      variant="danger-soft"
                      data-testid="configure-view-delete"
                      onPress={() => setDeleting(v)}
                    >
                      {t('views.delete')}
                    </Button>
                  </>
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
      <Link className={s.more} to={`/money/views${search}`}>
        {t('views.all')}
      </Link>
      <ConfirmDialog
        title={t('views.deleteTitle', { name: deleting?.name ?? '' })}
        message={t('views.deleteText')}
        confirmLabel={t('views.delete')}
        isOpen={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        onConfirm={() =>
          deleting ? remove.mutateAsync({ id: deleting.id }).then(refresh) : undefined
        }
      />
    </section>
  )
}

function Report() {
  const t = useT(configureMessages)
  const q = useQuery(ReportService.method.getReportPrefs, {})
  const queryClient = useQueryClient()
  const save = useMutation(ReportService.method.setReportPrefs)
  return (
    <section className={s.part} data-testid="configure-report">
      <p className={s.hint}>{t('report.hint')}</p>
      {q.data && (
        <Switch
          isSelected={q.data.monthlyTask}
          isDisabled={save.isPending}
          data-testid="configure-monthly-task"
          onChange={(on) =>
            void save
              .mutateAsync({ monthlyTask: on })
              .finally(() => queryClient.invalidateQueries({ queryKey: svcKey(ReportService) }))
          }
        >
          {t('report.task')}
        </Switch>
      )}
      {save.isSuccess && <p className={s.hint}>{t('report.saved')}</p>}
    </section>
  )
}
