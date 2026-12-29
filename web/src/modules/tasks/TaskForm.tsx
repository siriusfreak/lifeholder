import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { svcKey } from '../../api/rpcKeys.ts'
import { applyViolations, fieldViolations } from '../../api/violations.ts'
import { memberName } from '../../app/me.ts'
import { useRuleText } from '../../components/obligations/form.tsx'
import {
  CreateTaskRequestSchema,
  UpdateTaskRequestSchema,
} from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../ui/kit/DatePicker.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { type HouseholdMembers, useHouseholdMembers } from './members.ts'
import {
  Assignee,
  AssignTo,
  isShared,
  Recurrence as Rec,
  Rotation,
  type Task,
  TaskService,
  Visibility,
} from './queries.ts'
import { RecurrencePicker } from './RecurrencePicker.tsx'
import { type Recurrence, recurrenceOf, toFields } from './recurrence.ts'

// Who does a shared task: nobody in particular, me, another member by id (m:<id>), or in turns
// starting with me or with another member (alt:<id>; every member takes turns, ADR 0008 §4).
type AssignChoice = 'none' | 'me' | 'altMe' | `m:${string}` | `alt:${string}`

interface Values {
  title: string
  notes: string
  due: string
  shared: boolean
  assign: AssignChoice
  recur: Recurrence | null
}

function assignOf(task: Task | null, members: HouseholdMembers): AssignChoice {
  if (!task || task.assignee === undefined) return 'none'
  const alt = task.rotation === Rotation.ROUND_ROBIN
  if (task.assignee === Assignee.ME) return alt ? 'altMe' : 'me'
  const id = members.assigneeOf(task) ?? ''
  return alt ? `alt:${id}` : `m:${id}`
}

// The member a choice names besides the caller ('' for none, or a server that sent no id).
function memberOf(c: AssignChoice): string | undefined {
  if (c.startsWith('m:')) return c.slice(2)
  if (c.startsWith('alt:')) return c.slice(4)
  return undefined
}

const inTurns = (c: AssignChoice) => c === 'altMe' || c.startsWith('alt:')

function valuesOf(task: Task | null, members: HouseholdMembers): Values {
  return {
    title: task?.title ?? '',
    notes: task?.notes ?? '',
    due: task?.due ?? '',
    shared: task ? isShared(task) : false,
    assign: assignOf(task, members),
    recur: task ? recurrenceOf(task) : null,
  }
}

function newRequest(v: Values): MessageInitShape<typeof CreateTaskRequestSchema> {
  const shared = v.shared
  const member = memberOf(v.assign)
  return {
    title: v.title.trim(),
    notes: v.notes.trim(),
    visibility: shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
    ...(v.due ? { due: v.due } : {}),
    ...(v.recur ? toFields(v.recur) : { recurrence: Rec.NONE }),
    ...(shared && v.assign !== 'none'
      ? {
          assignee: member === undefined ? Assignee.ME : Assignee.OTHER,
          ...(member ? { assignToMemberId: member } : {}),
          ...(inTurns(v.assign) && v.recur ? { rotation: Rotation.ROUND_ROBIN } : {}),
        }
      : {}),
  }
}

const sameRecur = (a: Recurrence | null, b: Recurrence | null) =>
  a === b || (!!a && !!b && a.every === b.every && a.unit === b.unit && a.from === b.from)

// Only what changed goes out (UpdateTaskRequest: an unset field stays as it is).
function editRequest(
  task: Task,
  v: Values,
  members: HouseholdMembers,
): MessageInitShape<typeof UpdateTaskRequestSchema> {
  const before = valuesOf(task, members)
  const title = v.title.trim()
  const notes = v.notes.trim()
  const out: MessageInitShape<typeof UpdateTaskRequestSchema> = { id: task.id }
  if (title !== before.title) out.title = title
  if (notes !== before.notes) out.notes = notes
  if (v.due !== before.due) {
    if (v.due) out.due = v.due
    else out.clearDue = true
  }
  if (task.isMine && v.shared !== before.shared)
    out.visibility = v.shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE
  if (!sameRecur(v.recur, before.recur)) Object.assign(out, toFields(v.recur))
  if (v.shared && v.assign !== before.assign) {
    const member = memberOf(v.assign)
    out.assignee =
      v.assign === 'none' ? AssignTo.NONE : member === undefined ? AssignTo.ME : AssignTo.MEMBER
    if (member) out.assignToMemberId = member
    const alt = inTurns(v.assign)
    if (v.assign !== 'none' && alt !== (task.rotation === Rotation.ROUND_ROBIN))
      out.rotation = alt ? Rotation.ROUND_ROBIN : Rotation.NONE
  }
  return out
}

// «＋ Задача» and «Изменить» of a task (papers/tasks.html): what to do, notes, the due date, the
// repeat, shared or private and, for a shared one, who does it (in turns for a repeating one).
// Checked by CreateTaskRequest's or UpdateTaskRequest's own rules; only changed fields go out.
export function TaskForm({
  open,
  task,
  onClose,
  onCreated,
}: {
  open: boolean
  // null: a new task.
  task: Task | null
  onClose: () => void
  onCreated?: (id: string) => void
}) {
  const t = useT(messages)
  const rule = useRuleText()
  const errorText = useDescribeError()
  const members = useHouseholdMembers()
  const qc = useQueryClient()
  const create = useMutation(TaskService.method.createTask)
  const update = useMutation(TaskService.method.updateTask)
  const form = useForm<Values>({
    defaultValues: valuesOf(task, members),
    resolver: task
      ? protoResolver(UpdateTaskRequestSchema, (v: Values) => editRequest(task, v, members))
      : protoResolver(CreateTaskRequestSchema, newRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(valuesOf(task, members))
  }, [open, task?.id])
  const { errors, isSubmitting } = form.formState
  const shared = form.watch('shared')
  const recur = form.watch('recur')
  const save = form.handleSubmit(async (v) => {
    if (v.recur && !v.due) {
      form.setError('due', { type: 'needsDue' })
      return
    }
    try {
      if (task) {
        const req = editRequest(task, v, members)
        if (Object.keys(req).length > 1) await update.mutateAsync(req)
      } else {
        const res = await create.mutateAsync(newRequest(v))
        // The new task opens in its drawer instead of the form just closing (one change of the
        // URL: two in a row would lose the first).
        if (res.task && onCreated) {
          onCreated(res.task.id)
          return
        }
      }
      onClose()
    } catch (err) {
      // «The other member» where there are several (an outdated list of members): the form
      // says so instead of marking a field it does not have.
      const ambiguous = fieldViolations(err).some((v) => v.ruleId === 'tasks.ambiguous_member')
      if (ambiguous)
        form.setError('root', { type: 'server', message: t('error.tasks.ambiguous_member') })
      else if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void qc.invalidateQueries({ queryKey: svcKey(TaskService) })
    }
  })
  // Every other member by name; a member the task names that the profile does not list (yet)
  // stays selectable under the name the page has for them.
  const others = members.others.map((m) => ({ id: m.id, name: memberName(m) }))
  const current = memberOf(assignOf(task, members))
  if (current !== undefined && !others.some((m) => m.id === current))
    others.push({ id: current, name: members.name(current) ?? t('partner') })
  const assignOptions: { id: AssignChoice; label: string }[] = [
    { id: 'none', label: t('assign.none') },
    { id: 'me', label: t('assign.me') },
    ...others.map((m) => ({ id: `m:${m.id}` as const, label: m.name })),
    ...(recur
      ? [
          { id: 'altMe' as const, label: t('assign.altMe') },
          ...others.map((m) => ({
            id: `alt:${m.id}` as const,
            label: t('assign.altMember', { name: m.name }),
          })),
        ]
      : []),
  ]
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('task.kind')}
      icon="task"
      title={task ? t('form.editTask') : t('form.newTask')}
      onSubmit={save}
      submitting={isSubmitting}
      submitLabel={task ? t('form.save') : t('form.create')}
      testId="task-form"
      error={errors.root?.message ? t('failed', { reason: errors.root.message }) : undefined}
    >
      <Controller
        control={form.control}
        name="title"
        render={({ field }) => (
          <TextField
            label={t('form.title')}
            value={field.value}
            onChange={field.onChange}
            maxLength={300}
            description={t('form.titleHint')}
            errorMessage={rule(errors.title?.type)}
            data-testid="task-form-title"
          />
        )}
      />
      <Controller
        control={form.control}
        name="due"
        render={({ field }) => (
          <DatePicker
            label={t('form.due')}
            optional={!recur}
            value={field.value}
            onChange={field.onChange}
            errorMessage={
              errors.due?.type === 'needsDue' ? t('form.needsDue') : rule(errors.due?.type)
            }
          />
        )}
      />
      <Controller
        control={form.control}
        name="recur"
        render={({ field }) => (
          <RecurrencePicker
            t={t}
            value={field.value}
            onChange={field.onChange}
            testId="task-recur"
          />
        )}
      />
      <Controller
        control={form.control}
        name="notes"
        render={({ field }) => (
          <TextField
            label={t('form.notes')}
            optional
            multiline
            rows={3}
            maxLength={4000}
            value={field.value}
            onChange={field.onChange}
            errorMessage={rule(errors.notes?.type)}
          />
        )}
      />
      {(!task || task.isMine) && (
        <Controller
          control={form.control}
          name="shared"
          render={({ field }) => (
            <Switch
              isSelected={field.value}
              onChange={field.onChange}
              description={t('form.sharedHint')}
              data-testid="task-form-shared"
            >
              {t('form.shared')}
            </Switch>
          )}
        />
      )}
      {shared && (
        <Controller
          control={form.control}
          name="assign"
          render={({ field }) => (
            <Select<AssignChoice>
              label={t('form.assignee')}
              value={field.value}
              onChange={(v) => v && field.onChange(v)}
              options={assignOptions}
              data-testid="task-form-assignee"
            />
          )}
        />
      )}
    </FormDrawer>
  )
}
