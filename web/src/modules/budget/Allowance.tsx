import { useMutation } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import type { GetBudgetOverviewResponse } from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ConfirmDialog } from '../../ui/kit/Dialog.tsx'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { Bar } from './Envelopes.tsx'
import { AllowanceForm } from './forms.tsx'
import { amt, BudgetService, levelTone, useInvalidateBudget } from './queries.ts'

// dayBefore is the ISO day before an ISO day (a period's exclusive end → its last day).
function dayBefore(iso: string): string {
  const d = new Date(`${iso}T12:00:00Z`)
  d.setUTCDate(d.getUTCDate() - 1)
  return d.toISOString().slice(0, 10)
}

// «Карманные деньги»: the caller's own allowance with its bar (set or changed in a FormDrawer,
// removed after a question) and the partner's total when they share it — never a booking.
export function AllowanceSection({ t, o }: { t: T; o: GetBudgetOverviewResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  const [editing, setEditing] = useState(false)
  const [removing, setRemoving] = useState(false)
  const invalidate = useInvalidateBudget()
  const remove = useMutation(BudgetService.method.deleteBudgetAllowance)
  const a = o.allowance
  const p = o.partnerAllowance
  return (
    <section className={s.section} aria-labelledby={id} data-testid="budget-allowance">
      <header className={s.sectionHead}>
        <h2 id={id} className={s.h}>
          {t('allow.title')}
        </h2>
        <span className={s.sectionEnd}>
          {a && (
            <Button size="sm" variant="ghost" onPress={() => setRemoving(true)}>
              {t('allow.remove')}
            </Button>
          )}
          <Button size="sm" onPress={() => setEditing(true)} data-testid="budget-allowance-edit">
            {a ? t('env.edit') : t('allow.set')}
          </Button>
        </span>
      </header>
      <div className={s.allowRows}>
        <div className={s.allowRow} data-testid="budget-allowance-mine">
          {a ? (
            <>
              <span className={s.allowHead}>
                <strong className={s.mono} data-testid="budget-allowance-of">
                  {t('allow.of', {
                    spent: fmt.money(amt(a.spent)),
                    limit: fmt.money(amt(a.amount)),
                  })}
                </strong>
                <Chip tone={a.shareTotal ? 'info' : 'private'}>
                  {a.shareTotal ? t('allow.shared') : t('allow.notShared')}
                </Chip>
                <Chip tone={levelTone(a.level)}>{a.percent} %</Chip>
              </span>
              <Bar percent={a.percent} level={a.level} label={t('allow.title')} />
            </>
          ) : (
            <p className={s.muted}>{t('allow.none')}</p>
          )}
        </div>
        <div className={s.allowRow} data-testid="budget-allowance-partner">
          <span className={s.allowHead}>
            <strong>{t('allow.partner')}</strong>
            {p && (
              <>
                <span className={s.mono}>
                  {t('allow.partnerOf', {
                    spent: fmt.money(amt(p.spent)),
                    limit: fmt.money(amt(p.amount)),
                  })}
                </span>
                <Chip tone={levelTone(p.level)}>{p.percent} %</Chip>
              </>
            )}
          </span>
          {p ? (
            <>
              <Bar percent={p.percent} level={p.level} label={t('allow.partner')} />
              <span className={s.muted}>
                {t('allow.partnerAsOf', {
                  date: p.updatedAt ? fmt.date(new Date(Number(p.updatedAt.seconds) * 1000)) : '—',
                  from: fmt.date(p.periodStart),
                  to: fmt.date(dayBefore(p.periodEnd)),
                })}
              </span>
            </>
          ) : (
            <span className={s.muted}>{t('allow.partnerNone')}</span>
          )}
        </div>
      </div>
      <AllowanceForm
        t={t}
        open={editing}
        allowance={a}
        accounts={o.accounts}
        onClose={() => setEditing(false)}
      />
      <ConfirmDialog
        title={t('allow.confirmRemove')}
        message={t('allow.confirmRemoveText')}
        confirmLabel={t('allow.remove')}
        isOpen={removing}
        onOpenChange={setRemoving}
        onConfirm={async () => {
          await remove.mutateAsync({})
          await invalidate()
        }}
      />
    </section>
  )
}
