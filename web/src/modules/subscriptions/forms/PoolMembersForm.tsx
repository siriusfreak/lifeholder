import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useFieldArray, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  type Pool,
  type PoolMember,
  type PoolMemberInputSchema,
  PoolShareKind,
  SetSubscriptionPoolMembersRequestSchema,
} from '../../../gen/lifeholder/subscriptions/v1/pools_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { normalizeDecimalInput } from '../../../ui/kit/money.ts'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { PoolService, useInvalidateSubs } from '../queries.ts'
import { amountText, ruleText } from './common.ts'
import s from './forms.module.css'

interface Row {
  // Set for a participant already saved.
  memberId: string
  name: string
  ibans: string
  matchWords: string
  shareKind: PoolShareKind
  shareValue: string
  joinedOn: string
  leftOn: string
  // A changed share counts for every charge since joining (a correction), not from the next one.
  retro: boolean
  // The saved share, to tell whether it changed.
  origKind: PoolShareKind
  origValue: string
}

interface Values {
  members: Row[]
}

const decimal = (v: string) => normalizeDecimalInput(v)

function rowOf(m: PoolMember | undefined, locale: string): Row {
  return {
    memberId: m?.id ?? '',
    name: m?.name ?? '',
    ibans: (m?.ibans ?? []).join(', '),
    matchWords: m?.matchWords ?? '',
    shareKind: m?.shareKind || PoolShareKind.EQUAL,
    shareValue: amountText(m?.shareValue, locale),
    joinedOn: m?.joinedOn ?? '',
    leftOn: m?.leftOn ?? '',
    retro: false,
    origKind: m?.shareKind || PoolShareKind.EQUAL,
    origValue: m?.shareValue ?? '',
  }
}

function shareChanged(r: Row): boolean {
  if (!r.memberId) return false
  if (r.shareKind !== r.origKind) return true
  return (
    r.shareKind !== PoolShareKind.EQUAL && Number(decimal(r.shareValue)) !== Number(r.origValue)
  )
}

function inputOf(r: Row): MessageInitShape<typeof PoolMemberInputSchema> {
  return {
    ...(r.memberId ? { id: r.memberId } : {}),
    name: r.name.trim(),
    ibans: r.ibans
      .split(/[,;\n]/)
      .map((x) => x.replace(/\s+/g, '').toUpperCase())
      .filter(Boolean),
    matchWords: r.matchWords.trim(),
    shareKind: r.shareKind,
    ...(r.shareKind !== PoolShareKind.EQUAL ? { shareValue: decimal(r.shareValue) } : {}),
    ...(r.joinedOn ? { joinedOn: r.joinedOn } : {}),
    ...(r.leftOn ? { leftOn: r.leftOn } : {}),
    ...(r.retro && r.joinedOn && shareChanged(r) ? { shareSince: r.joinedOn } : {}),
  }
}

// «Участники складчины»: who shares the subscription, how (equally, a per cent, a fixed amount
// per charge), how their transfers are recognised (IBAN, words in the purpose), and since and
// until when. A share changed for an existing participant counts from the next charge unless the
// change is a correction for every charge since joining.
export function PoolMembersForm({
  open,
  pool,
  onClose,
}: {
  open: boolean
  pool: Pool
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const set = useMutation(PoolService.method.setSubscriptionPoolMembers)
  const start = (): Values => {
    const current = pool.members.filter((m) => !m.isOwner)
    return {
      members:
        current.length > 0 ? current.map((m) => rowOf(m, locale)) : [rowOf(undefined, locale)],
    }
  }
  const toRequest = (v: Values) => ({
    id: pool.subscriptionId,
    members: v.members.filter((r) => r.name.trim()).map(inputOf),
  })
  const form = useForm<Values>({
    defaultValues: start(),
    resolver: protoResolver(SetSubscriptionPoolMembersRequestSchema, toRequest),
  })
  const rows = useFieldArray({ control: form.control, name: 'members' })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(start())
  }, [open, pool.subscriptionId])
  const { errors, isSubmitting } = form.formState
  const values = form.watch('members')
  const missing = values.some(
    (r) => r.name.trim() && r.shareKind !== PoolShareKind.EQUAL && !decimal(r.shareValue),
  )
  const save = form.handleSubmit(async (v) => {
    try {
      await set.mutateAsync(toRequest(v))
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as 'members', e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('pool.title')}
      icon="users"
      title={pool.members.length > 0 ? t('pool.edit') : t('pool.setup')}
      onSubmit={() => save()}
      submitLabel={t('pool.f.save')}
      submitting={isSubmitting || missing}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-pool-form"
    >
      <p className="muted small">{t('pool.f.hint')}</p>
      {rows.fields.map((f, i) => {
        const r = values[i]
        const err = errors.members?.[i]
        return (
          <fieldset key={f.id} className={s.poolRow} data-testid="subs-pool-row">
            <legend className="muted small">{t('pool.f.participant', { n: i + 1 })}</legend>
            <FormRow>
              <Controller
                control={form.control}
                name={`members.${i}.name`}
                render={({ field }) => (
                  <TextField
                    label={t('pool.f.name')}
                    maxLength={100}
                    value={field.value}
                    onChange={field.onChange}
                    errorMessage={ruleText(t, err?.name?.type)}
                  />
                )}
              />
              <Controller
                control={form.control}
                name={`members.${i}.ibans`}
                render={({ field }) => (
                  <TextField
                    label={t('pool.f.iban')}
                    optional
                    placeholder="DE89 3704 0044 0532 0130 00"
                    value={field.value}
                    onChange={field.onChange}
                    errorMessage={ruleText(t, err?.ibans?.type)}
                  />
                )}
              />
            </FormRow>
            <Controller
              control={form.control}
              name={`members.${i}.matchWords`}
              render={({ field }) => (
                <TextField
                  label={t('pool.f.words')}
                  optional
                  maxLength={200}
                  value={field.value}
                  onChange={field.onChange}
                />
              )}
            />
            <FormRow>
              <Controller
                control={form.control}
                name={`members.${i}.shareKind`}
                render={({ field }) => (
                  <Select
                    label={t('pool.f.kind')}
                    value={field.value}
                    onChange={(v) => v !== null && field.onChange(v)}
                    options={[
                      { id: PoolShareKind.EQUAL, label: t('pool.f.kind.equal') },
                      { id: PoolShareKind.PERCENT, label: t('pool.f.kind.percent') },
                      { id: PoolShareKind.FIXED, label: t('pool.f.kind.fixed') },
                    ]}
                  />
                )}
              />
              {r && r.shareKind !== PoolShareKind.EQUAL && (
                <Controller
                  control={form.control}
                  name={`members.${i}.shareValue`}
                  render={({ field }) => (
                    <TextField
                      label={
                        r.shareKind === PoolShareKind.PERCENT
                          ? t('pool.f.percent')
                          : t('pool.f.fixed')
                      }
                      inputMode="decimal"
                      value={field.value}
                      onChange={field.onChange}
                      errorMessage={ruleText(t, err?.shareValue?.type)}
                    />
                  )}
                />
              )}
            </FormRow>
            {r && shareChanged(r) && (
              <Controller
                control={form.control}
                name={`members.${i}.retro`}
                render={({ field }) => (
                  <Checkbox isSelected={field.value} onChange={field.onChange}>
                    {t('pool.f.retro')}
                    {!field.value && <span className="muted small"> · {t('pool.f.fromNext')}</span>}
                  </Checkbox>
                )}
              />
            )}
            <FormRow>
              <Controller
                control={form.control}
                name={`members.${i}.joinedOn`}
                render={({ field }) => (
                  <DatePicker
                    label={t('pool.f.joined')}
                    optional
                    value={field.value}
                    onChange={field.onChange}
                  />
                )}
              />
              <Controller
                control={form.control}
                name={`members.${i}.leftOn`}
                render={({ field }) => (
                  <DatePicker
                    label={t('pool.f.left')}
                    optional
                    value={field.value}
                    onChange={field.onChange}
                  />
                )}
              />
            </FormRow>
            <Button
              size="sm"
              variant="ghost"
              data-testid="subs-pool-f-remove"
              onPress={() => rows.remove(i)}
            >
              {t('pool.f.remove')}
            </Button>
          </fieldset>
        )
      })}
      <Button
        size="sm"
        icon={<Icon name="plus" size={16} />}
        data-testid="subs-pool-f-add"
        onPress={() => rows.append(rowOf(undefined, locale))}
      >
        {t('pool.f.add')}
      </Button>
    </FormDrawer>
  )
}
