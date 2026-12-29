import type { JsonObject } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import {
  Controller,
  type FieldErrors,
  type FieldPath,
  useFieldArray,
  useForm,
} from 'react-hook-form'
import { fieldViolations } from '../../api/violations.ts'
import { CreateRuleRequestSchema } from '../../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { actionLabel, eventLabel } from './labels.ts'
import { DryRunSummary } from './parts.tsx'
import s from './pipelines.module.css'
import {
  DRY_RUN_EVENTS,
  fieldTypeName,
  PipelineService,
  type Rule,
  useInvalidatePipelines,
  Visibility,
} from './queries.ts'

const MAX_STEPS = 5

interface StepValues {
  action: string
  // The params as typed: a JSON object.
  params: string
  auto: boolean
}

interface RuleValues {
  name: string
  triggerKind: string
  condition: string
  visibility: 'private' | 'household'
  steps: StepValues[]
}

const blankStep: StepValues = { action: '', params: '{}', auto: false }

function initial(rule: Rule | undefined): RuleValues {
  if (!rule) {
    return { name: '', triggerKind: '', condition: '', visibility: 'private', steps: [blankStep] }
  }
  return {
    name: rule.name,
    triggerKind: rule.triggerKind,
    condition: rule.condition,
    visibility: rule.visibility === Visibility.HOUSEHOLD ? 'household' : 'private',
    steps: rule.steps.map((st) => ({
      action: st.action,
      params: JSON.stringify(st.params ?? {}, null, 2),
      auto: st.auto ?? false,
    })),
  }
}

// The params of a step as an object, or undefined when the text is not a JSON object.
function parseParams(text: string): JsonObject | undefined {
  try {
    const v: unknown = JSON.parse(text.trim() || '{}')
    if (typeof v !== 'object' || v === null || Array.isArray(v)) return undefined
    return v as JsonObject
  } catch {
    return undefined
  }
}

interface Input {
  name: string
  triggerKind: string
  condition: string
  visibility: Visibility
  steps: { action: string; params: JsonObject; auto: boolean }[]
}

function toInput(v: RuleValues): Input {
  return {
    name: v.name.trim(),
    triggerKind: v.triggerKind,
    condition: v.condition,
    visibility: v.visibility === 'household' ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
    steps: v.steps.map((st) => ({
      action: st.action,
      params: parseParams(st.params) ?? {},
      auto: st.auto,
    })),
  }
}

// The form field a server violation names: proto names ("trigger_kind", "steps[0].params.title",
// "rule.condition" of a dry run) to the form's ("triggerKind", "steps.0.params"); the rest of a
// param's path goes in front of the message.
function formField(protoField: string): { name: string; prefix: string } | undefined {
  const path = protoField.replace(/\[(\d+)\]/g, '.$1').replace(/^rule\./, '')
  const [head = '', i, part, ...rest] = path.split('.')
  if (head === 'name' || head === 'condition' || head === 'visibility')
    return { name: head, prefix: '' }
  if (head === 'trigger_kind' || head === 'triggerKind') return { name: 'triggerKind', prefix: '' }
  if (head !== 'steps') return undefined
  if (i === undefined || !/^\d+$/.test(i)) return { name: 'root.steps', prefix: '' }
  if (part === 'action' || part === 'auto') return { name: `steps.${i}.${part}`, prefix: '' }
  return { name: `steps.${i}.params`, prefix: rest.length > 0 ? `${rest.join('.')}: ` : '' }
}

function errorAt(
  errors: FieldErrors<RuleValues>,
  name: string,
): { type?: string; message?: string } | undefined {
  let at: unknown = errors
  for (const part of name.split('.')) at = (at as Record<string, unknown> | undefined)?.[part]
  return at as { type?: string; message?: string } | undefined
}

// RuleEditor creates or edits a rule in a form drawer. The request's own rules check it first
// (protoResolver), the params must be JSON objects; the server then type-checks the condition and
// every step against the trigger's fields and the action schemas, and its violations land on their
// fields with the checker's words. «Проверить» validates and dry-runs the draft without saving.
export function RuleEditor({
  open,
  rule,
  onDone,
  onClose,
}: {
  open: boolean
  rule: Rule | undefined
  onDone: (id: string) => void
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidatePipelines()
  const catalog = useQuery(PipelineService.method.getCatalog, {}, { staleTime: 5 * 60_000 })
  const create = useMutation(PipelineService.method.createRule)
  const update = useMutation(PipelineService.method.updateRule)
  const check = useMutation(PipelineService.method.dryRunDraft)
  const rules = protoResolver<RuleValues, typeof CreateRuleRequestSchema>(
    CreateRuleRequestSchema,
    (v) => ({ ...toInput(v), enabled: false }),
  )
  const form = useForm<RuleValues>({
    defaultValues: initial(rule),
    resolver: async (values, ctx, o) => {
      const res = await rules(values, ctx, o)
      const errors: Record<string, unknown> = { ...res.errors }
      let bad = Object.keys(errors).length > 0
      if (values.name.trim() === '') {
        errors.name = { type: 'required', message: t('editor.err.required') }
        bad = true
      }
      if (values.triggerKind === '') {
        errors.triggerKind = { type: 'required', message: t('editor.err.required') }
        bad = true
      }
      values.steps.forEach((st, i) => {
        if (parseParams(st.params)) return
        const steps = (errors.steps ?? []) as Record<string, unknown>[]
        steps[i] = { ...steps[i], params: { type: 'json', message: t('editor.paramsInvalid') } }
        errors.steps = steps
        bad = true
      })
      return bad ? { values: {}, errors: errors as FieldErrors<RuleValues> } : res
    },
  })
  const { control, formState } = form
  const steps = useFieldArray({ control, name: 'steps' })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) {
      form.reset(initial(rule))
      check.reset()
    }
  }, [open, rule?.id])

  // A refusal: violations on their fields (the checker's own words for a rule that does not
  // type-check), anything else under the form.
  const refused = (err: unknown) => {
    let landed = false
    for (const v of fieldViolations(err)) {
      const f = formField(v.protoField)
      if (!f) continue
      const message = v.ruleId === 'invalid_rule' && v.message ? v.message : ruleText(v.ruleId)
      form.setError(f.name as FieldPath<RuleValues>, {
        type: v.ruleId,
        message: f.prefix + message,
      })
      landed = true
    }
    if (!landed) form.setError('root.server', { type: 'server', message: errorText(err) })
  }
  const ruleText = (type: string): string => {
    if (type.endsWith('max_len')) return t('editor.err.tooLong')
    if (type.endsWith('max_items')) return t('editor.err.tooMany')
    if (type === 'required' || type.endsWith('min_len')) return t('editor.err.required')
    return t('editor.err.invalid')
  }
  const message = (name: string) => {
    const e = errorAt(formState.errors, name)
    if (!e) return undefined
    return e.message || ruleText(e.type ?? '')
  }

  const save = form.handleSubmit(async (v) => {
    try {
      const input = toInput(v)
      const res = rule
        ? await update.mutateAsync({ id: rule.id, ...input })
        : await create.mutateAsync({ ...input, enabled: false })
      await invalidate()
      onDone(res.rule?.id ?? rule?.id ?? '')
    } catch (err) {
      refused(err)
    }
  })
  const runCheck = form.handleSubmit(async (v) => {
    try {
      await check.mutateAsync({ rule: toInput(v), limit: DRY_RUN_EVENTS })
    } catch (err) {
      refused(err)
    }
  })

  const triggerKind = form.watch('triggerKind')
  const values = form.watch('steps')
  const selected = catalog.data?.triggers.find((tr) => tr.kind === triggerKind)
  const result = check.data?.dryRunResult
  const rootError = formState.errors.root?.server?.message
  const stepsError = formState.errors.root?.steps?.message

  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="rule"
      title={rule ? t('editor.edit') : t('editor.new')}
      onSubmit={() => save()}
      submitting={formState.isSubmitting}
      submitLabel={t('editor.save')}
      error={rootError}
      width={560}
      testId="rule-editor"
      footerStart={
        <Button
          isDisabled={check.isPending}
          onPress={() => void runCheck()}
          data-testid="editor-check"
        >
          {check.isPending ? t('dry.running') : t('editor.check')}
        </Button>
      }
    >
      <Controller
        control={control}
        name="name"
        render={({ field }) => (
          <TextField
            label={t('editor.name')}
            maxLength={200}
            value={field.value}
            onChange={field.onChange}
            errorMessage={message('name')}
          />
        )}
      />
      <Controller
        control={control}
        name="triggerKind"
        render={({ field }) => (
          <Select<string>
            label={t('editor.trigger')}
            placeholder={t('editor.triggerPick')}
            value={field.value || null}
            onChange={(k) => field.onChange(k ?? '')}
            options={(catalog.data?.triggers ?? []).map((tr) => ({
              id: tr.kind,
              label: withCode(eventLabel(locale, tr.kind), tr.kind),
            }))}
            errorMessage={message('triggerKind')}
          />
        )}
      />
      <Controller
        control={control}
        name="condition"
        render={({ field }) => (
          <div className={s.codeField}>
            <TextField
              label={t('editor.condition')}
              optional
              multiline
              rows={3}
              spellCheck="false"
              value={field.value}
              onChange={field.onChange}
              description={t('editor.conditionHint', {
                fields:
                  selected?.fields.map((f) => `${f.name}: ${fieldTypeName(f.type)}`).join(', ') ||
                  '—',
                functions: catalog.data?.functions.join(', ') ?? '',
              })}
              errorMessage={message('condition')}
              data-testid="editor-condition"
            />
          </div>
        )}
      />

      <fieldset className={s.steps}>
        <legend className={s.legend}>{t('editor.steps')}</legend>
        {steps.fields.map((item, i) => {
          const info = catalog.data?.actions.find((a) => a.kind === values[i]?.action)
          const manualOnly = info !== undefined && !info.autoApprove
          return (
            <fieldset key={item.id} className={s.stepForm} data-testid="editor-step">
              <legend className={s.stepHead}>{t('editor.stepN', { n: i + 1 })}</legend>
              <Controller
                control={control}
                name={`steps.${i}.action`}
                render={({ field }) => (
                  <Select<string>
                    label={t('editor.action')}
                    placeholder={t('editor.actionPick')}
                    value={field.value || null}
                    onChange={(k) => field.onChange(k ?? '')}
                    options={(catalog.data?.actions ?? []).map((a) => ({
                      id: a.kind,
                      label: withCode(actionLabel(locale, a.kind), a.kind),
                    }))}
                    errorMessage={message(`steps.${i}.action`)}
                  />
                )}
              />
              <Controller
                control={control}
                name={`steps.${i}.params`}
                render={({ field }) => (
                  <div className={s.codeField}>
                    <TextField
                      label={t('editor.params')}
                      multiline
                      rows={4}
                      spellCheck="false"
                      value={field.value}
                      onChange={field.onChange}
                      description={t('editor.paramsHint')}
                      errorMessage={message(`steps.${i}.params`)}
                    />
                  </div>
                )}
              />
              <Controller
                control={control}
                name={`steps.${i}.auto`}
                render={({ field }) => (
                  <Checkbox
                    isSelected={field.value && !manualOnly}
                    isDisabled={manualOnly}
                    onChange={field.onChange}
                  >
                    {manualOnly ? t('editor.autoNo') : t('editor.auto')}
                  </Checkbox>
                )}
              />
              {message(`steps.${i}.auto`) && (
                <p className={s.error} role="alert">
                  {message(`steps.${i}.auto`)}
                </p>
              )}
              {steps.fields.length > 1 && (
                <span>
                  <Button variant="ghost" size="sm" onPress={() => steps.remove(i)}>
                    <Icon name="trash" size={16} />
                    {t('editor.removeStep')}
                  </Button>
                </span>
              )}
            </fieldset>
          )
        })}
        {stepsError && (
          <p className={s.error} role="alert">
            {stepsError}
          </p>
        )}
        {steps.fields.length < MAX_STEPS && (
          <span className={s.addStep}>
            <Button onPress={() => steps.append({ ...blankStep })}>
              <Icon name="plus" size={16} />
              {t('editor.addStep')}
            </Button>
          </span>
        )}
      </fieldset>

      <Controller
        control={control}
        name="visibility"
        render={({ field }) => (
          <Select<'private' | 'household'>
            label={t('editor.visibility')}
            value={field.value}
            onChange={(k) => k && field.onChange(k)}
            options={[
              { id: 'private', label: t('editor.private') },
              { id: 'household', label: t('editor.household') },
            ]}
            errorMessage={message('visibility')}
          />
        )}
      />
      {result && <DryRunSummary t={t} result={result} />}
      {!rule && <p className={s.hint}>{t('editor.saveHint')}</p>}
    </FormDrawer>
  )
}

// An option names the kind and keeps its code: conditions and the agent refer to the code.
function withCode(label: string, code: string): string {
  return label === code ? code : `${label} (${code})`
}
