import { useMutation } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import type {
  GetBudgetOverviewResponse,
  Move,
  Pot,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button, IconButton } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ConfirmDialog, question } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { Bar } from './Envelopes.tsx'
import { MoveForm, PotForm } from './forms.tsx'
import { amt, BudgetService, Level, num, useInvalidateBudget } from './queries.ts'

const potLevel = (p: Pot) => (p.done ? Level.OK : Level.UNSPECIFIED)

// What a pot still needs: «175,00 € в месяц до 30.06.2027», the target reached, or nothing.
function needText(t: T, fmt: ReturnType<typeof useLocale>['fmt'], p: Pot): string {
  if (p.done) return t('pots.done')
  if (num(p.monthlyNeed) <= 0) return ''
  return p.targetDate
    ? t('pots.needUntil', { amount: fmt.money(amt(p.monthlyNeed)), date: fmt.date(p.targetDate) })
    : t('pots.need', { amount: fmt.money(amt(p.monthlyNeed)) })
}

// «Копилки»: each pot with what it holds of its target and what it needs a month; a row opens the
// pot's drawer, «Новая копилка» the form.
export function Pots({
  t,
  o,
  onOpen,
}: {
  t: T
  o: GetBudgetOverviewResponse
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  const id = useId()
  const [adding, setAdding] = useState(false)
  return (
    <section className={s.section} aria-labelledby={id} data-testid="budget-pots">
      <header className={s.sectionHead}>
        <h2 id={id} className={s.h}>
          {t('pots.title')}
        </h2>
        <span className={s.sectionEnd}>
          <Button
            size="sm"
            icon={<Icon name="plus" size={14} />}
            onPress={() => setAdding(true)}
            data-testid="budget-pot-add"
          >
            {t('pots.new')}
          </Button>
        </span>
      </header>
      {o.pots.length === 0 ? (
        <p className={s.muted}>{t('pots.empty')}</p>
      ) : (
        <ul className={s.pots}>
          {o.pots.map((p) => (
            <li key={p.id} data-testid="budget-pot" data-archived={p.archived ? '' : undefined}>
              <button
                type="button"
                className={s.pot}
                onClick={() => onOpen(p.id)}
                data-record-open={p.id}
              >
                <span className={s.potHead}>
                  <strong>{p.name}</strong>
                  {p.archived && <Chip>{t('pots.archived')}</Chip>}
                  {p.isShared ? <Chip tone="info">{t('env.shared')}</Chip> : null}
                  <Chip>
                    {p.accountName ? t('pots.linked', { name: p.accountName }) : t('pots.virtual')}
                  </Chip>
                </span>
                <span className={s.mono}>
                  {p.savedKnown
                    ? t('pots.saved', {
                        saved: fmt.money(amt(p.saved)),
                        target: fmt.money(amt(p.target)),
                      })
                    : t('pots.unknown')}
                </span>
                <Bar percent={p.progress} level={potLevel(p)} label={p.name} />
                <span className={s.muted}>{needText(t, fmt, p)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <PotForm t={t} open={adding} accounts={o.accounts} onClose={() => setAdding(false)} />
    </section>
  )
}

// One pot (?pot=<id>): what it holds, what it needs, its latest moves (each deletable after a
// question) and the actions: put in or take out (a virtual pot), edit, archive, delete.
export function PotDrawer({
  t,
  o,
  id,
  onMove,
  onClose,
}: {
  t: T
  o: GetBudgetOverviewResponse
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateBudget()
  const update = useMutation(BudgetService.method.updateBudgetPot)
  const remove = useMutation(BudgetService.method.deleteBudgetPot)
  const removeMove = useMutation(BudgetService.method.deleteBudgetPotMove)
  const [form, setForm] = useState<'edit' | 'move' | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [move, setMove] = useState<Move | null>(null)
  const ids = o.pots.map((p) => p.id)
  const index = id ? ids.indexOf(id) : -1
  const p = index >= 0 ? o.pots[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null && p !== undefined,
    onClose,
    kind: t('pots.kind'),
    icon: 'archive' as const,
    testId: 'budget-pot-drawer',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!p) return <RecordDrawer {...common} />
  const virtual = !p.accountId
  const archive = () =>
    update
      .mutateAsync({
        id: p.id,
        name: p.name,
        target: amt(p.target),
        ...(p.targetDate ? { targetDate: p.targetDate } : {}),
        ...(num(p.monthly) !== 0 ? { monthly: amt(p.monthly) } : {}),
        ...(p.accountId ? { accountId: p.accountId } : {}),
        archived: !p.archived,
      })
      .then(invalidate)
  return (
    <>
      <RecordDrawer
        {...common}
        title={p.name}
        amount={
          <span className={s.drawerAmount}>
            <Amount value={amt(p.saved)} size="lg" tone="none" />
            <span className={s.muted}>{t('env.ofLimit', { limit: fmt.money(amt(p.target)) })}</span>
          </span>
        }
        meta={
          <>
            <Chip tone={p.done ? 'ok' : 'neutral'}>{p.progress} %</Chip>
            {p.isShared && <Chip tone="info">{t('env.shared')}</Chip>}
            {p.archived && <Chip>{t('pots.archived')}</Chip>}
            {p.monthsLeft !== undefined && (
              <Chip tone="date">{t('pots.monthsLeft', { n: p.monthsLeft })}</Chip>
            )}
          </>
        }
        byline={
          <span className={s.col}>
            <Bar percent={p.progress} level={potLevel(p)} label={p.name} />
            <span className={s.muted}>{needText(t, fmt, p) || t('pots.need0')}</span>
          </span>
        }
        status={
          <div className={s.col} data-testid="budget-pot-body">
            {virtual ? (
              <>
                <h3 className={s.h3}>{t('pots.moves')}</h3>
                {p.moves.length === 0 ? (
                  <p className={s.muted}>{t('pots.noMoves')}</p>
                ) : (
                  <ul className={s.txList}>
                    {p.moves.map((m) => (
                      <li key={m.id} className={s.moveRow}>
                        <span className={s.txDate}>{fmt.date(m.day)}</span>
                        <span className={s.txName}>{m.note}</span>
                        <Amount value={amt(m.amount)} sign="always" />
                        {m.isMine && (
                          <IconButton
                            size="sm"
                            label={t('pots.moveDelete')}
                            icon={<Icon name="trash" size={14} />}
                            onPress={() => setMove(m)}
                          />
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </>
            ) : (
              <p className={s.muted}>{t('pots.linkedHint', { name: p.accountName ?? '' })}</p>
            )}
            <p className={s.muted}>{t('pots.transferHint')}</p>
          </div>
        }
        footer={
          <div className={s.drawerFoot}>
            <Button variant="danger-soft" onPress={() => setDeleting(true)}>
              {t('pots.delete')}
            </Button>
            <Button variant="ghost" onPress={() => void archive()} isDisabled={update.isPending}>
              {p.archived ? t('pots.unarchive') : t('pots.archive')}
            </Button>
            <Button onPress={() => setForm('edit')}>{t('pots.edit')}</Button>
            {virtual && !p.archived && (
              <Button variant="pri" onPress={() => setForm('move')} data-testid="budget-pot-move">
                {t('pots.moveTitle')}
              </Button>
            )}
          </div>
        }
      />
      <PotForm
        t={t}
        open={form === 'edit'}
        pot={p}
        accounts={o.accounts}
        onClose={() => setForm(null)}
      />
      <MoveForm t={t} open={form === 'move'} pot={p} onClose={() => setForm(null)} />
      <ConfirmDialog
        {...question(t('pots.confirmDelete', { name: p.name }))}
        icon={<Icon name="trash" />}
        isOpen={deleting}
        onOpenChange={setDeleting}
        onConfirm={async () => {
          await remove.mutateAsync({ id: p.id })
          onClose()
          await invalidate()
        }}
      />
      <ConfirmDialog
        {...question(
          t('pots.confirmMoveDelete', {
            amount: fmt.money(amt(move?.amount)),
            date: move ? fmt.date(move.day) : '',
          }),
        )}
        icon={<Icon name="trash" />}
        isOpen={move !== null}
        onOpenChange={(open) => !open && setMove(null)}
        onConfirm={async () => {
          if (move) await removeMove.mutateAsync({ id: p.id, moveId: move.id })
          await invalidate()
        }}
      />
    </>
  )
}
