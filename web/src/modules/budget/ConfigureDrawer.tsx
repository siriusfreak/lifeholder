import { useMutation, useQuery } from '@connectrpc/connect-query'
import { lazy, Suspense, useId } from 'react'
import { useSearchParams } from 'react-router'
import { SelectCtl, TextCtl, useObligationForm } from '../../components/obligations/form.tsx'
import { SaveBudgetSettingsRequestSchema } from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Drawer } from '../../ui/Drawer.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { TabPanel, Tabs } from '../../ui/kit/Tabs.tsx'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { messages } from './i18n.ts'
import {
  BudgetService,
  MODES,
  type ModeName,
  modeName,
  modeOf,
  PeriodMode,
  Person,
  useInvalidateBudget,
} from './queries.ts'

const PARTS = ['period', 'thresholds'] as const
type Part = (typeof PARTS)[number]

// The forecast's low-balance thresholds are money's: their code loads with the part.
const Thresholds = lazy(() => import('../money/forecast/Thresholds.tsx'))

// «План и капитал → ⚙ Настроить» (PLAN §3 stage 5: no settings card on the budget page) as a
// drawer over any page of the hub, ?configure=<part>: how the household's budget period is cut
// (a calendar month, a day, or the learnt pay day) with the check that learns it now, and each
// account's low-balance threshold for the forecast.
export default function ConfigureDrawer({ onClose }: { onClose: () => void }) {
  const t = useT(messages)
  const id = useId()
  const [params, setParams] = useSearchParams()
  const raw = params.get('configure') ?? ''
  const part: Part = (PARTS as readonly string[]).includes(raw) ? (raw as Part) : 'period'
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
      width={520}
      mode="overlay"
      testId="plan-configure"
      header={
        <h2 id={`${id}-title`} className={s.drawerTitle}>
          {t('cfg.title')}
        </h2>
      }
    >
      <Tabs
        label={t('cfg.tabs')}
        size="sm"
        items={PARTS.map((p) => ({ id: p, label: t(`cfg.${p}`) }))}
        selectedKey={part}
        onSelectionChange={pick}
      >
        <TabPanel id="period">{part === 'period' && <PeriodSettings t={t} />}</TabPanel>
        <TabPanel id="thresholds">
          {part === 'thresholds' && (
            <Suspense fallback={<Skeleton rows={3} label={t('loading')} />}>
              <Thresholds />
            </Suspense>
          )}
        </TabPanel>
      </Tabs>
    </Drawer>
  )
}

interface PeriodValues {
  periodMode: ModeName
  anchorDay: string
  paydayPerson: 'me' | 'partner'
}

// The budget period: when it starts, the day of the month or whose pay day, and what was learnt.
function PeriodSettings({ t }: { t: T }) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateBudget()
  const q = useQuery(BudgetService.method.getBudgetOverview, {})
  const save = useMutation(BudgetService.method.saveBudgetSettings)
  const check = useMutation(BudgetService.method.checkBudget)
  const st = q.data?.settings
  const f = useObligationForm({
    open: st !== undefined,
    deps: [st?.periodMode, st?.anchorDay, st?.paydayPerson],
    initial: (): PeriodValues => ({
      periodMode: modeName(st?.periodMode),
      anchorDay: String(st?.anchorDay || 1),
      paydayPerson: st?.paydayPerson === Person.PARTNER ? 'partner' : 'me',
    }),
    schema: SaveBudgetSettingsRequestSchema,
    toRequest: (v: PeriodValues) => ({
      periodMode: modeOf(v.periodMode),
      anchorDay: v.periodMode === 'month' ? 1 : Number(v.anchorDay) || 0,
      ...(v.periodMode === 'payday'
        ? { paydayPerson: v.paydayPerson === 'partner' ? Person.PARTNER : Person.ME }
        : {}),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: () => undefined,
  })
  if (q.isPending) return <Skeleton rows={3} label={t('loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} inline />
  const { control } = f.form
  const err = f.errors
  const mode = f.form.watch('periodMode')
  return (
    <form
      className={s.part}
      data-testid="budget-settings"
      onSubmit={(e) => {
        e.preventDefault()
        void f.save()
      }}
    >
      {st?.periodMode === PeriodMode.PAYDAY && (
        <p className={s.muted} data-testid="budget-payday">
          {st.learnedOn
            ? st.anchorDay === 31
              ? t('set.learnedLast', { date: fmt.date(st.learnedOn) })
              : t('set.learned', { day: st.anchorDay, date: fmt.date(st.learnedOn) })
            : t('set.notLearned', { day: st.anchorDay })}
        </p>
      )}
      <SelectCtl
        control={control}
        errors={err}
        name="periodMode"
        label={t('set.mode')}
        options={MODES.map((m) => ({ id: m, label: t(`set.mode.${m}`) }))}
      />
      {mode !== 'month' && (
        <TextCtl
          control={control}
          errors={err}
          name="anchorDay"
          label={t('set.day')}
          inputMode="numeric"
          testId="budget-day"
        />
      )}
      {mode === 'payday' && (
        <>
          <SelectCtl
            control={control}
            errors={err}
            name="paydayPerson"
            label={t('set.person')}
            options={[
              { id: 'me', label: t('set.person.me') },
              { id: 'partner', label: t('set.person.partner') },
            ]}
          />
          <p className={s.muted}>{t('set.shift')}</p>
        </>
      )}
      <p className={s.muted}>{t('set.shared')}</p>
      {f.error && (
        <p className={s.error} role="alert">
          {f.error}
        </p>
      )}
      <div className={s.formActions}>
        <Button
          type="submit"
          variant="pri"
          isDisabled={f.submitting}
          data-testid="budget-settings-save"
        >
          {save.isSuccess && !f.form.formState.isDirty ? t('set.saved') : t('set.save')}
        </Button>
        <Button
          variant="ghost"
          isDisabled={check.isPending}
          onPress={() => check.mutate({})}
          data-testid="budget-check"
        >
          {check.isSuccess ? t('check.queued') : t('cfg.check')}
        </Button>
      </div>
      <p className={s.muted}>{t('cfg.checkHint')}</p>
    </form>
  )
}
