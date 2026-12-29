import { Link } from 'react-router'
import { isRecordKind, links } from '../../../app/links.ts'
import { nameOf } from '../../../components/comments/queries.ts'
import { RequestKind } from '../../../gen/lifeholder/comments/v1/comments_pb.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon, type IconName } from '../../../ui/icons.tsx'
import { Button, ButtonLink } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { TaskStatus, useUpdateTask, Visibility } from '../../tasks/queries.ts'
import { messages } from '../i18n.ts'
import type { Item } from '../queries.ts'
import s from './HumanRow.module.css'

type T = TFunction<MessageKey<typeof messages>>

type Human = Exclude<Item, { kind: 'decision' }>

// Where a deadline opens: its task, or the record it comes from (a subscription's cancel-by, a
// tax year).
function deadlineHref(item: Extract<Item, { kind: 'deadline' }>): string {
  const d = item.deadline
  if (d.task) return links.record('task', d.task.id)
  const src = d.source
  if (src && isRecordKind(src.subjectKind)) {
    // A tax record opens in its year (the tax page reads ?year=, else its default year).
    const year =
      src.subjectKind.startsWith('tax_') && d.year !== undefined
        ? { params: { year: String(d.year) } }
        : {}
    return links.record(src.subjectKind, src.subjectId, year)
  }
  if (d.year !== undefined || d.kind !== 'cancel_by') return links.hub('papers', { tab: 'tax' })
  return links.hub('papers', { tab: 'tasks' })
}

function When({ t, days }: { t: T; days: number | undefined }) {
  if (days === undefined) return null
  if (days < 0)
    return (
      <Chip tone="danger" icon={<span className={s.dot} />}>
        {t('row.overdueDays', { n: -days })}
      </Chip>
    )
  if (days === 0) return <Chip tone="warn">{t('row.today')}</Chip>
  return null
}

// A person's item of the queue (shell/shell-home.html, the rows under the plans): a deadline or
// to-do, a comment that waits for the caller, a bank alert, a rule on trial. Icon, what, where
// from, how urgent, and its one action.
export function HumanRow({ item, focused }: { item: Human; focused?: boolean }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const done = useUpdateTask()
  let icon: IconName = 'task'
  let tone = 'neutral'
  let title = ''
  let meta: string[] = []
  let action = null
  // Where the title opens: a deadline its task or record, a comment its thread.
  let href = ''
  let days: number | undefined
  switch (item.kind) {
    case 'deadline': {
      const d = item.deadline
      days = item.days
      const invoice = !d.task && (d.kind === 'pay_by' || d.kind === 'debit_on')
      icon = d.task ? 'task' : d.kind === 'cancel_by' ? 'repeat' : invoice ? 'receipt' : 'calendar'
      tone = days < 0 ? 'danger' : 'neutral'
      const what = d.task
        ? t('row.task')
        : d.kind === 'cancel_by'
          ? t('row.cancelBy')
          : d.kind === 'pay_by'
            ? t('row.payBy')
            : d.kind === 'debit_on'
              ? t('row.debitOn')
              : t('row.deadline')
      // A deadline without a label still says what it is (its task's title, or its kind).
      title = d.label || d.task?.title || what
      meta = [
        what,
        d.due ? fmt.date(`${d.due}T12:00:00`) : '',
        d.visibility === Visibility.HOUSEHOLD ? t('row.shared') : '',
      ]
      href = deadlineHref(item)
      const task = d.task
      action = task ? (
        <Button
          size="sm"
          aria-label={t('row.doneLabel', { title })}
          isDisabled={done.isPending}
          onPress={() => done.mutate({ id: task.id, status: TaskStatus.DONE })}
        >
          {t('row.done')}
        </Button>
      ) : (
        <ButtonLink size="sm" variant="ghost" href={deadlineHref(item)}>
          {t('row.open')}
        </ButtonLink>
      )
      break
    }
    case 'comment': {
      const it = item.item
      const r = it.forMe[0]
      href = it.subject?.url ?? ''
      icon = 'chat'
      tone = 'info'
      const asker = r ? nameOf(item.members, r.askerId, t('row.you'), t('row.partner')) : ''
      title = it.subject?.title || t('row.record')
      meta = [
        r
          ? t(r.kind === RequestKind.QUESTION ? 'row.question' : 'row.review', { asker })
          : t('row.mentioned'),
      ]
      action = (
        <ButtonLink size="sm" href={it.subject?.url ?? ''}>
          {t('row.answer')}
        </ButtonLink>
      )
      break
    }
    case 'account': {
      const a = item.account
      icon = 'alert'
      tone = 'warn'
      const account = item.name || t('row.account')
      title = t(
        a.status === 'drift' ? 'row.drift' : a.status === 'stale' ? 'row.stale' : 'row.gap',
        {
          account,
        },
      )
      meta = [t('row.money')]
      action = (
        <ButtonLink size="sm" href={links.hub('money', { tab: 'accounts' })}>
          {t('row.check')}
        </ButtonLink>
      )
      break
    }
    case 'debit': {
      const d = item.debit
      days = item.days
      icon = 'card'
      tone = 'danger'
      title = t('row.debit', { name: d.name })
      meta = [
        t(`row.reason.${d.reason}` as MessageKey<typeof messages>),
        d.amount ? fmt.money(d.amount.amount, d.amount.currency) : '',
        d.returnBy ? t('row.debitReturn', { date: fmt.date(`${d.returnBy}T12:00:00`) }) : '',
      ]
      action = (
        <ButtonLink size="sm" href={links.hub('money', { tab: 'accounts' })}>
          {t('row.check')}
        </ButtonLink>
      )
      break
    }
    case 'instruction': {
      const x = item.instruction
      icon = 'rule'
      tone = 'warn'
      title = t('row.instruction', { no: x.no, who: x.editedByName || '—' })
      meta = [t('row.instructionMeta')]
      action = (
        <ButtonLink
          size="sm"
          href={`/system/agents/instructions?instruction=${encodeURIComponent(x.id)}`}
        >
          {t('row.open')}
        </ButtonLink>
      )
      break
    }
    case 'rule': {
      icon = 'rule'
      title = t('row.rule', { name: item.rule.name })
      meta = [t('row.ruleMeta')]
      action = (
        <ButtonLink
          size="sm"
          href={`${links.hub('system', { tab: 'automation' })}?rule=${encodeURIComponent(item.rule.id)}`}
        >
          {t('row.open')}
        </ButtonLink>
      )
      break
    }
  }
  return (
    <li
      className={s.row}
      tabIndex={-1}
      data-queue-key={item.key}
      aria-current={focused ? 'true' : undefined}
      data-focused={focused ? '' : undefined}
      data-kind={item.kind}
    >
      <span className={s.icon} data-tone={tone} aria-hidden="true">
        <Icon name={icon} size={16} />
      </span>
      <span className={s.main}>
        <span className={s.title}>{href ? <Link to={href}>{title}</Link> : title}</span>
        <span className={s.meta}>{meta.filter(Boolean).join(' · ')}</span>
      </span>
      <When t={t} days={days} />
      <span className={s.action}>{action}</span>
    </li>
  )
}
