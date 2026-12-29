import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { memberName } from '../../app/me.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { MenuButton, MenuItem } from '../../ui/kit/Menu.tsx'
import { RecordDrawer, type RecordNav, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { CaseLinks } from './CaseLinks.tsx'
import { messages } from './i18n.ts'
import { type HouseholdMembers, useHouseholdMembers } from './members.ts'
import { AssigneeChip, DueChip, OwnerChip } from './parts.tsx'
import {
  Assignee,
  AssignTo,
  addDays,
  instant,
  isRecurring,
  isShared,
  Recurrence,
  Rotation,
  type Task,
  TaskOrigin,
  type TaskPatch,
  TaskPriority,
  TaskService,
  TaskStatus,
} from './queries.ts'
import { describeRecurrence } from './RecurrencePicker.tsx'
import { recurrenceOf } from './recurrence.ts'
import { sourceHref, sourceName, type T } from './rows.ts'
import { TaskForm } from './TaskForm.tsx'
import s from './tasks.module.css'

type Tab = 'details' | 'links'

// A task in the drawer (?open=task:<id>, papers/tasks.html «Задача»): its due date, whose it is
// and who does it, the notes, the repeat and where it came from; «Готово», «Отложить», «Изменить»
// and the rest at the foot. The list's row carries the task; GetTask reads one that is not in it
// (a link from a notification).
export function TaskDrawer({
  id,
  listed,
  today,
  nav,
  onClose,
}: {
  id: string | null
  listed: Task | undefined
  today: string
  nav: RecordNav
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const members = useHouseholdMembers()
  const [tab, setTab] = useState<Tab>('details')
  const [editing, setEditing] = useState(false)
  const read = useQuery(TaskService.method.getTask, { id: id ?? '' }, { enabled: !!id && !listed })
  const task = listed ?? read.data?.task
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh tab per task.
  useEffect(() => setTab('details'), [id])
  const common = {
    open: id !== null,
    onClose,
    kind: t('task.kind'),
    icon: 'task' as const,
    nav,
    testId: 'task-drawer',
    closeTestId: 'task-drawer-close',
  }
  if (!task) {
    return (
      <RecordDrawer
        {...common}
        status={<p className={s.muted}>{read.isError ? t('task.gone') : t('loading')}</p>}
      />
    )
  }
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'details',
      label: t('task.tab.details'),
      render: () => <Details t={t} task={task} today={today} members={members} />,
    },
    {
      id: 'links',
      label: t('task.tab.links'),
      render: () => <Links t={t} task={task} />,
    },
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={task.title}
        meta={
          <>
            <DueChip t={t} due={task.due} today={today} />
            <OwnerChip
              t={t}
              isMine={task.isMine}
              shared={isShared(task)}
              owner={members.name(task.ownerId)}
            />
            <AssigneeChip t={t} task={task} members={members} />
            {task.priority === TaskPriority.HIGH && <Chip tone="danger">{t('row.urgent')}</Chip>}
            {task.snoozedUntil && task.snoozedUntil > today && (
              <Chip>{t('row.snoozed', { date: fmt.date(task.snoozedUntil) })}</Chip>
            )}
          </>
        }
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <Foot
            t={t}
            task={task}
            today={today}
            members={members}
            onEdit={() => setEditing(true)}
            onGone={onClose}
          />
        }
      />
      <TaskForm open={editing} task={task} onClose={() => setEditing(false)} />
    </>
  )
}

function Details({
  t,
  task,
  today,
  members,
}: {
  t: T
  task: Task
  today: string
  members: HouseholdMembers
}) {
  const { fmt } = useLocale()
  const recur = recurrenceOf(task)
  const shared = isShared(task)
  const who =
    task.assignee === Assignee.ME
      ? t('task.whoMe')
      : task.assignee === Assignee.OTHER
        ? (members.name(members.assigneeOf(task)) ?? t('partner'))
        : t('task.whoAnyone')
  // A round robin over some members names them in turn order; over everyone it says so.
  const turns =
    task.rotation === Rotation.ROUND_ROBIN && task.rotationMemberIds.length > 0
      ? task.rotationMemberIds.map((id) => members.name(id) ?? t('partner')).join(' → ')
      : undefined
  const created = instant(task.createdAt)
  const origin =
    task.origin === TaskOrigin.ACTION
      ? t('task.origin.action')
      : task.origin === TaskOrigin.MODULE
        ? t('task.origin.module')
        : t('task.origin.user')
  return (
    <div className={s.tab}>
      <p className={s.muted}>
        {!task.isMine ? t('task.partners') : shared ? null : t('task.private')}
      </p>
      <section className={s.sec}>
        <h3 className={s.secTitle}>{t('task.notes')}</h3>
        {task.notes ? (
          <Notes t={t} text={task.notes} />
        ) : (
          <p className={s.muted}>{t('task.noNotes')}</p>
        )}
      </section>
      <dl className={s.kv}>
        <div>
          <dt>{t('task.due')}</dt>
          <dd>{task.due ? fmt.date(task.due) : t('task.noDue')}</dd>
        </div>
        <div>
          <dt>{t('task.repeat')}</dt>
          <dd data-testid="task-repeat">
            {recur ? describeRecurrence(t, recur) : t('task.noRepeat')}
          </dd>
        </div>
        {shared && (
          <div>
            <dt>{t('task.who')}</dt>
            <dd data-testid="task-who">
              {who}
              {task.rotation === Rotation.ROUND_ROBIN
                ? ` · ${turns ? t('task.rotationOf', { names: turns }) : t('task.rotation')}`
                : ''}
            </dd>
          </div>
        )}
        {task.snoozedUntil && task.snoozedUntil > today && (
          <div>
            <dt>{t('group.snoozed')}</dt>
            <dd>{fmt.date(task.snoozedUntil)}</dd>
          </div>
        )}
        <div>
          <dt>{t('task.created')}</dt>
          <dd>
            {created ? fmt.date(created) : '—'} · {origin}
          </dd>
        </div>
      </dl>
    </div>
  )
}

const NOTES_FOLD = 280

function Notes({ t, text }: { t: T; text: string }) {
  const [open, setOpen] = useState(false)
  const long = text.length > NOTES_FOLD
  const shown = open || !long ? text : `${text.slice(0, NOTES_FOLD).trimEnd()}…`
  return (
    <>
      <p className={s.pre} data-testid="task-notes">
        {shown}
      </p>
      {long && (
        <Button variant="link" size="sm" onPress={() => setOpen((v) => !v)} aria-expanded={open}>
          {open ? t('task.notesLess') : t('task.notesMore')}
        </Button>
      )}
    </>
  )
}

function Links({ t, task }: { t: T; task: Task }) {
  const href = sourceHref(task.source, task.category)
  const src = sourceName(task.source)
  return (
    <div className={s.tab}>
      <section className={s.sec}>
        <h3 className={s.secTitle}>{t('task.source')}</h3>
        {href ? (
          <p className={s.line}>
            <span className={s.muted}>{t(`source.${src}`)}</span>{' '}
            <Link to={href} data-testid="task-source">
              {t('task.sourceOpen')}
            </Link>
          </p>
        ) : (
          <p className={s.muted}>{t('task.noSource')}</p>
        )}
      </section>
      <CaseLinks kind="task" id={task.id} title={task.title} />
    </div>
  )
}

// The foot of a task: «Готово», «Отложить» and «Ещё» for everyone who sees it, «Изменить» and
// «Удалить…» for what the person may change.
function Foot({
  t,
  task,
  today,
  members,
  onEdit,
  onGone,
}: {
  t: T
  task: Task
  today: string
  members: HouseholdMembers
  onEdit: () => void
  onGone: () => void
}) {
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const refresh = () => void qc.invalidateQueries({ queryKey: svcKey(TaskService) })
  const update = useMutation(TaskService.method.updateTask, { onSettled: refresh })
  const remove = useMutation(TaskService.method.deleteTask, { onSettled: refresh })
  const patch = (p: TaskPatch) => update.mutate({ ...p, id: task.id })
  const shared = isShared(task)
  const snoozed = !!task.snoozedUntil && task.snoozedUntil > today
  const err = update.error ?? remove.error
  // A document's series follows its owner's sync, so only the owner may skip one of its tasks.
  const canSkip = isRecurring(task) && (task.isMine || task.source?.subjectKind !== 'document')
  return (
    <div className={s.foot}>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
      <div className={s.footRow}>
        {task.isMine && (
          <Button
            variant="ghost"
            isDisabled={remove.isPending}
            onPress={() =>
              void confirm({
                title: t('task.deleteConfirm', { title: task.title }),
                ...(shared ? { message: t('task.deleteHint') } : {}),
                tone: 'danger',
                confirmLabel: t('task.delete').replace('…', ''),
                onConfirm: async () => {
                  await remove.mutateAsync({ id: task.id })
                  onGone()
                },
              })
            }
            data-testid="task-delete"
          >
            {t('task.delete')}
          </Button>
        )}
        <span className={s.grow} />
        <MenuButton label={t('task.more')} size="md" variant="ghost" placement="top end">
          {snoozed && (
            <MenuItem onAction={() => patch({ clearSnooze: true })}>{t('task.unsnooze')}</MenuItem>
          )}
          {task.priority === TaskPriority.HIGH ? (
            <MenuItem onAction={() => patch({ priority: TaskPriority.NORMAL })}>
              {t('task.deescalate')}
            </MenuItem>
          ) : (
            <MenuItem onAction={() => patch({ priority: TaskPriority.HIGH })}>
              {t('task.escalate')}
            </MenuItem>
          )}
          {canSkip && <MenuItem onAction={() => patch({ skip: true })}>{t('task.skip')}</MenuItem>}
          {/* A household of one has nobody to hand it over to. */}
          {shared && task.assignee !== undefined && members.others.length > 0 && (
            <MenuItem onAction={() => patch({ swap: true })}>{t('task.swap')}</MenuItem>
          )}
          {shared && task.assignee !== Assignee.ME && (
            <MenuItem onAction={() => patch({ assignee: AssignTo.ME })}>
              {t('task.assignMe')}
            </MenuItem>
          )}
          {shared &&
            members.others
              .filter((m) => m.id !== members.assigneeOf(task))
              .map((m) => (
                <MenuItem
                  key={m.id}
                  onAction={() => patch({ assignee: AssignTo.MEMBER, assignToMemberId: m.id })}
                >
                  {t('task.assignMember', { name: memberName(m) })}
                </MenuItem>
              ))}
          {shared && task.assignee !== undefined && (
            <MenuItem onAction={() => patch({ assignee: AssignTo.NONE })}>
              {t('task.assignNone')}
            </MenuItem>
          )}
          {shared && task.assignee !== undefined && isRecurring(task) && (
            <MenuItem
              onAction={() =>
                patch({
                  rotation:
                    task.rotation === Rotation.ROUND_ROBIN ? Rotation.NONE : Rotation.ROUND_ROBIN,
                })
              }
            >
              {task.rotation === Rotation.ROUND_ROBIN ? t('task.rotateOff') : t('task.rotateOn')}
            </MenuItem>
          )}
          {isRecurring(task) && (
            <MenuItem onAction={() => patch({ recurrence: Recurrence.NONE })}>
              {t('recur.none')}
            </MenuItem>
          )}
          <MenuItem onAction={() => patch({ status: TaskStatus.DISMISSED })}>
            {t('task.dismiss')}
          </MenuItem>
        </MenuButton>
        <MenuButton label={t('act.snooze')} size="md" placement="top end">
          {([1, 7, 30] as const).map((n) => (
            <MenuItem key={n} onAction={() => patch({ snoozedUntil: addDays(today, n) })}>
              {t(`task.snooze${n}`)}
            </MenuItem>
          ))}
        </MenuButton>
        <Button onPress={onEdit} data-testid="task-edit">
          {t('task.edit')}
        </Button>
        <Button
          variant="pri"
          isDisabled={update.isPending}
          onPress={() =>
            update.mutate({ id: task.id, status: TaskStatus.DONE }, { onSuccess: onGone })
          }
          data-testid="task-done"
        >
          {t('act.done')}
        </Button>
      </div>
      {dialog}
    </div>
  )
}
