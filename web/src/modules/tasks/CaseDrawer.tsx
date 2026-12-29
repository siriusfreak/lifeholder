import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { currentUrl } from '../../app/legacy.ts'
import { links } from '../../app/links.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { DocumentService } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, IconButton } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { DateField } from '../../ui/kit/DatePicker.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordNav, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { CaseForm } from './CaseForm.tsx'
import {
  type CaseDetail,
  CasesService,
  type Item,
  ItemKind,
  isClosed,
  itemName,
  kindName,
  Status,
  statusName,
  todayIso,
  useInvalidateCases,
} from './cases.ts'
import { messages } from './i18n.ts'
import { DueChip, OwnerChip } from './parts.tsx'
import { isShared, type Task, TaskStatus, useUpdateTask } from './queries.ts'
import type { T } from './rows.ts'
import s from './tasks.module.css'

type Tab = 'details' | 'timeline' | 'documents'

// A case in the drawer (?open=case:<id>, papers/tasks.html «Дело»): Детали with its steps (the
// topic's hints with the law behind them, each a task in one press), its open tasks and its facts;
// Хронология with what happened (documents, payments, mail, tasks, notes) and a note to add;
// Документы with the case's documents and a search to add one. A private document or email in a
// shared case stays its owner's: the server leaves it out for the spouse.
export function CaseDrawer({
  id,
  tasks,
  today,
  nav,
  onClose,
}: {
  id: string | null
  // The open tasks of the case, from the list.
  tasks: readonly Task[]
  today: string
  nav: RecordNav
  onClose: () => void
}) {
  const t = useT(messages)
  const [tab, setTab] = useState<Tab>('details')
  const [editing, setEditing] = useState(false)
  const q = useQuery(CasesService.method.getCase, { id: id ?? '' }, { enabled: !!id })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh tab per case.
  useEffect(() => setTab('details'), [id])
  const c = q.data?.case
  const common = {
    open: id !== null,
    onClose,
    kind: t('case.kind'),
    icon: 'folder' as const,
    nav,
    testId: 'case-drawer',
    closeTestId: 'case-drawer-close',
  }
  if (!c) {
    return (
      <RecordDrawer
        {...common}
        status={<p className={s.muted}>{q.isError ? t('case.gone') : t('loading')}</p>}
      />
    )
  }
  const docs = c.timeline.filter((it) => it.kind === ItemKind.DOCUMENT)
  const next = tasks
    .map((x) => x.due)
    .filter((d): d is string => !!d)
    .sort()[0]
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'details',
      label: t('case.tab.details'),
      render: () => <Details t={t} c={c} tasks={tasks} today={today} />,
    },
    {
      id: 'timeline',
      label: t('case.tab.timeline'),
      count: c.timeline.length,
      render: () => <Timeline t={t} c={c} />,
    },
    {
      id: 'documents',
      label: t('case.tab.documents'),
      count: docs.length,
      render: () => <Documents t={t} c={c} docs={docs} />,
    },
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={c.title}
        meta={
          <>
            {next && !isClosed(c) && <DueChip t={t} due={next} today={today} />}
            <Chip tone={c.status === Status.WAITING ? 'warn' : isClosed(c) ? 'plain' : 'ok'}>
              {t(`status.${statusName(c.status)}`)}
            </Chip>
            <OwnerChip t={t} isMine={c.isMine} shared={isShared(c)} />
            <Chip tone="outline">{t(`topic.${kindName(c.kind)}`)}</Chip>
          </>
        }
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={<Foot t={t} c={c} onEdit={() => setEditing(true)} onGone={onClose} />}
      />
      <CaseForm open={editing} c={c} onClose={() => setEditing(false)} />
    </>
  )
}

function Details({
  t,
  c,
  tasks,
  today,
}: {
  t: T
  c: CaseDetail
  tasks: readonly Task[]
  today: string
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const steps = useQuery(CasesService.method.caseSteps, { id: c.id })
  const done = useUpdateTask()
  const addTask = useMutation(CasesService.method.addCaseTask, {
    onSettled: () => void invalidate(),
  })
  const [title, setTitle] = useState('')
  const [due, setDue] = useState('')
  const err = addTask.error ?? done.error
  return (
    <div className={s.tab}>
      {!c.isMine && <p className={s.muted}>{t('case.notMine')}</p>}
      <section className={s.sec} data-testid="case-tasks">
        <h3 className={s.secTitle}>{t('case.tasks')}</h3>
        {tasks.length === 0 ? (
          <p className={s.muted}>{t('case.tasksNone')}</p>
        ) : (
          <ul className={s.plain}>
            {tasks.map((x) => (
              <li key={x.id} className={s.step}>
                <span className={s.grow}>
                  <Link to={links.record('task', x.id)}>{x.title}</Link>
                </span>
                <DueChip t={t} due={x.due} today={today} />
                <Button
                  size="sm"
                  isDisabled={done.isPending}
                  onPress={() => done.mutate({ id: x.id, status: TaskStatus.DONE })}
                  aria-label={t('act.doneLabel', { title: x.title })}
                >
                  {t('act.done')}
                </Button>
              </li>
            ))}
          </ul>
        )}
        <form
          className={s.inline}
          onSubmit={(e) => {
            e.preventDefault()
            if (!title.trim()) return
            addTask.mutate(
              { id: c.id, title: title.trim(), ...(due ? { dueOn: due } : {}) },
              {
                onSuccess: () => {
                  setTitle('')
                  setDue('')
                },
              },
            )
          }}
        >
          <div className={s.grow}>
            <TextField
              label={t('case.newTask')}
              value={title}
              onChange={setTitle}
              maxLength={300}
              data-testid="case-task-title"
            />
          </div>
          <DateField label={t('case.newTaskDue')} optional value={due} onChange={setDue} />
          <Button
            type="submit"
            isDisabled={!title.trim() || addTask.isPending}
            data-testid="case-task-add"
          >
            {t('case.addTask')}
          </Button>
        </form>
      </section>
      <section className={s.sec} data-testid="case-steps">
        <h3 className={s.secTitle}>{t('case.steps')}</h3>
        <p className={s.muted}>{t('case.stepsHint')}</p>
        {steps.data && steps.data.items.length > 0 ? (
          <ul className={s.plain}>
            {steps.data.items.map((x) => (
              <li key={x.key} className={s.step} data-testid="case-step">
                <span className={s.grow}>
                  {x.title}
                  {x.dueOn ? <span className={s.muted}> · {fmt.date(x.dueOn)}</span> : null}
                  {x.notes ? <span className={s.note}>{x.notes}</span> : null}
                  {x.law ? (
                    <a className={s.law} href={x.url} target="_blank" rel="noreferrer noopener">
                      {x.law}
                    </a>
                  ) : null}
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={addTask.isPending}
                  onPress={() =>
                    addTask.mutate({
                      id: c.id,
                      title: x.title,
                      ...(x.dueOn ? { dueOn: x.dueOn } : {}),
                    })
                  }
                  data-testid="case-step-add"
                >
                  {t('case.stepAdd')}
                </Button>
              </li>
            ))}
          </ul>
        ) : steps.data ? (
          <p className={s.muted}>{t('case.stepsNone')}</p>
        ) : null}
      </section>
      <section className={s.sec}>
        <h3 className={s.secTitle}>{t('case.facts')}</h3>
        <dl className={s.kv}>
          <div>
            <dt>{t('case.topic')}</dt>
            <dd>{t(`topic.${kindName(c.kind)}`)}</dd>
          </div>
          {c.reference && (
            <div>
              <dt>{t('case.reference')}</dt>
              <dd className={s.mono}>{c.reference}</dd>
            </div>
          )}
          <div>
            <dt>{t('case.opened')}</dt>
            <dd>{fmt.date(c.openedOn)}</dd>
          </div>
          {c.closedOn && (
            <div>
              <dt>{t('case.closedOn')}</dt>
              <dd>{fmt.date(c.closedOn)}</dd>
            </div>
          )}
        </dl>
        {c.notes && <p className={s.pre}>{c.notes}</p>}
      </section>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </div>
  )
}

function ItemLine({
  t,
  it,
  onRemove,
  busy,
}: {
  t: T
  it: Item
  onRemove: () => void
  busy: boolean
}) {
  const { fmt } = useLocale()
  const kind = itemName(it.kind)
  const href =
    it.kind === ItemKind.DOCUMENT && it.subjectId
      ? links.document(it.subjectId)
      : it.url
        ? currentUrl(it.url)
        : undefined
  const name = it.kind === ItemKind.NOTE ? it.note : it.title
  // A task's or a dunning letter's name ends with its day as the server writes it for agents
  // («Kaution zurückfordern · 2026-11-28»); the reader gets it in their locale.
  const title = it.title.replace(/ · (\d{4}-\d{2}-\d{2})$/, (_, d: string) => ` · ${fmt.date(d)}`)
  return (
    <li className={s.item} data-testid="case-item">
      <span className={s.itemDate}>{it.occurredOn ? fmt.date(it.occurredOn) : ''}</span>
      <span className={s.itemBody}>
        <span className={s.muted}>{t(`item.${kind}`)}</span>
        {it.kind === ItemKind.NOTE ? (
          <span className={s.pre}>{it.note}</span>
        ) : it.unavailable ? (
          <span className={s.muted}>{t('item.unavailable')}</span>
        ) : href ? (
          <Link to={href}>{title}</Link>
        ) : (
          <span>{title}</span>
        )}
        {it.visibility === Visibility.PRIVATE && it.isMine && (
          <Chip tone="private">{t('item.private')}</Chip>
        )}
      </span>
      <IconButton
        label={t('case.remove', { title: name || t(`item.${kind}`) })}
        icon={<Icon name="x" size={14} />}
        size="sm"
        isDisabled={busy}
        onPress={onRemove}
        data-testid="case-item-remove"
      />
    </li>
  )
}

function Timeline({ t, c }: { t: T; c: CaseDetail }) {
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const remove = useMutation(CasesService.method.removeCaseItem, {
    onSettled: () => void invalidate(),
  })
  const add = useMutation(CasesService.method.addCaseItem, { onSettled: () => void invalidate() })
  const [note, setNote] = useState('')
  const [day, setDay] = useState(todayIso())
  const err = remove.error ?? add.error
  return (
    <div className={s.tab}>
      {c.timeline.length === 0 ? (
        <p className={s.muted}>{t('case.timelineEmpty')}</p>
      ) : (
        <ol className={s.timeline} data-testid="case-timeline">
          {c.timeline.map((it) => (
            <ItemLine
              key={it.id}
              t={t}
              it={it}
              busy={remove.isPending}
              onRemove={() => remove.mutate({ id: c.id, itemId: it.id })}
            />
          ))}
        </ol>
      )}
      <form
        className={s.inline}
        onSubmit={(e) => {
          e.preventDefault()
          if (!note.trim()) return
          add.mutate(
            {
              id: c.id,
              kind: ItemKind.NOTE,
              note: note.trim(),
              ...(day ? { occurredOn: day } : {}),
            },
            { onSuccess: () => setNote('') },
          )
        }}
      >
        <div className={s.grow}>
          <TextField
            label={t('case.note')}
            placeholder={t('case.notePlaceholder')}
            value={note}
            onChange={setNote}
            maxLength={2000}
            data-testid="case-note"
          />
        </div>
        <DateField label={t('case.noteDay')} value={day} onChange={setDay} />
        <Button
          type="submit"
          isDisabled={!note.trim() || add.isPending}
          data-testid="case-note-add"
        >
          {t('case.addNote')}
        </Button>
      </form>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </div>
  )
}

function Documents({ t, c, docs }: { t: T; c: CaseDetail; docs: readonly Item[] }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const remove = useMutation(CasesService.method.removeCaseItem, {
    onSettled: () => void invalidate(),
  })
  const add = useMutation(CasesService.method.addCaseItem, { onSettled: () => void invalidate() })
  const [q, setQ] = useState('')
  const term = q.trim()
  const found = useQuery(
    DocumentService.method.listDocuments,
    { q: term, scope: listScope.all, pageSize: 8 },
    { enabled: term.length >= 2 },
  )
  const inCase = new Set(docs.map((d) => d.subjectId))
  const err = remove.error ?? add.error
  return (
    <div className={s.tab}>
      {docs.length === 0 ? (
        <p className={s.muted}>{t('case.docsNone')}</p>
      ) : (
        <ol className={s.timeline}>
          {docs.map((it) => (
            <ItemLine
              key={it.id}
              t={t}
              it={it}
              busy={remove.isPending}
              onRemove={() => remove.mutate({ id: c.id, itemId: it.id })}
            />
          ))}
        </ol>
      )}
      <section className={s.sec}>
        <TextField
          type="search"
          label={t('case.docSearch')}
          placeholder={t('case.docSearchHint')}
          value={q}
          onChange={setQ}
          maxLength={200}
          data-testid="case-doc-search"
        />
        {found.data &&
          (found.data.items.length === 0 ? (
            <p className={s.muted}>{t('case.docNone')}</p>
          ) : (
            <ul className={s.plain}>
              {found.data.items
                .filter((d) => !inCase.has(d.id))
                .map((d) => (
                  <li key={d.id} className={s.step}>
                    <span className={s.grow}>
                      {d.label || d.title}
                      <span className={s.muted}> · {fmt.date(d.effectiveDate)}</span>
                    </span>
                    <Button
                      size="sm"
                      variant="ghost"
                      isDisabled={add.isPending}
                      aria-label={t('case.docAddLabel', { title: d.label || d.title })}
                      onPress={() =>
                        add.mutate({ id: c.id, kind: ItemKind.DOCUMENT, subjectId: d.id })
                      }
                      data-testid="case-doc-add"
                    >
                      {t('case.docAdd')}
                    </Button>
                  </li>
                ))}
            </ul>
          ))}
      </section>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </div>
  )
}

// The foot of a case: delete and sharing for its owner; edit, close or reopen for both.
function Foot({
  t,
  c,
  onEdit,
  onGone,
}: {
  t: T
  c: CaseDetail
  onEdit: () => void
  onGone: () => void
}) {
  const errorText = useDescribeError()
  const invalidate = useInvalidateCases()
  const { confirm, dialog } = useConfirm()
  const update = useMutation(CasesService.method.updateCase, { onSettled: () => void invalidate() })
  const share = useMutation(CasesService.method.setCaseVisibility, {
    onSettled: () => void invalidate(),
  })
  const remove = useMutation(CasesService.method.deleteCase, { onSettled: () => void invalidate() })
  const shared = isShared(c)
  const err = update.error ?? share.error ?? remove.error
  return (
    <div className={s.foot}>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
      <div className={s.footRow}>
        {c.isMine && (
          <Button
            variant="ghost"
            isDisabled={remove.isPending}
            onPress={() =>
              void confirm({
                title: t('case.deleteConfirm', { title: c.title }),
                message: t('case.deleteHint'),
                tone: 'danger',
                confirmLabel: t('case.delete').replace('…', ''),
                onConfirm: async () => {
                  await remove.mutateAsync({ id: c.id })
                  onGone()
                },
              })
            }
            data-testid="case-delete"
          >
            {t('case.delete')}
          </Button>
        )}
        <span className={s.grow} />
        {c.isMine && (
          <Button
            variant="ghost"
            isDisabled={share.isPending}
            onPress={() =>
              share.mutate({
                id: c.id,
                visibility: shared ? Visibility.PRIVATE : Visibility.HOUSEHOLD,
              })
            }
            data-testid="case-share"
          >
            {shared ? t('case.unshare') : t('case.share')}
          </Button>
        )}
        <Button onPress={onEdit} data-testid="case-edit">
          {t('case.edit')}
        </Button>
        <Button
          variant={isClosed(c) ? 'default' : 'pri'}
          isDisabled={update.isPending}
          onPress={() =>
            update.mutate({ id: c.id, status: isClosed(c) ? Status.OPEN : Status.CLOSED })
          }
          data-testid="case-close"
        >
          {isClosed(c) ? t('case.reopen') : t('case.close')}
        </Button>
      </div>
      {dialog}
    </div>
  )
}
