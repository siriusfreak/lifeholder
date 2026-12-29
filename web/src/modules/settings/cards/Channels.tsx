import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import { type Control, Controller, type FieldErrors, useController } from 'react-hook-form'
import {
  SelectCtl,
  TextCtl,
  useObligationForm,
  useRuleText,
} from '../../../components/obligations/form.tsx'
import {
  CreateNotifyChannelRequestSchema,
  UpdateNotifyChannelRequestSchema,
} from '../../../gen/lifeholder/notify/v1/notify_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon } from '../../../ui/icons.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../../ui/kit/Dialog.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { TimeField } from '../../../ui/kit/TimeField.tsx'
import { Switch } from '../../../ui/kit/Toggle.tsx'
import { notifyMessages } from './notificationsI18n.ts'
import s from './notify.module.css'
import {
  ChannelKind,
  Detail,
  type NotifyChannel,
  NotifyService,
  QUIET_END,
  QUIET_START,
  quietOf,
  toHHMM,
  useInvalidateNotify,
  validNtfyTopic,
} from './notify.ts'

type T = TFunction<MessageKey<typeof notifyMessages>>

// The caller's push channels (ntfy, webhook): each with its hint (never the target itself), a test
// send, on/off, its settings in a drawer and a confirmed delete; «Добавить канал» opens the same
// drawer for a new one.
export function Channels({
  channels,
  allowedHosts,
  defaultServer,
}: {
  channels: readonly NotifyChannel[]
  allowedHosts: readonly string[]
  defaultServer: string
}) {
  const t = useT(notifyMessages)
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<NotifyChannel | null>(null)
  return (
    <div className={s.group} data-testid="notify-channels">
      <div className={s.groupHead}>
        <h3 className={s.groupTitle}>{t('channels.title')}</h3>
        <Button
          size="sm"
          icon={<Icon name="plus" size={16} />}
          onPress={() => setAdding(true)}
          data-testid="notify-add"
        >
          {t('channels.add')}
        </Button>
      </div>
      {channels.length === 0 ? (
        <p className={s.lead} data-testid="notify-no-channels">
          {t('channels.none')}
        </p>
      ) : (
        <ul className={s.items}>
          {channels.map((c) => (
            <ChannelRow key={c.id} t={t} channel={c} onEdit={() => setEditing(c)} />
          ))}
        </ul>
      )}
      <AddChannel
        open={adding}
        onClose={() => setAdding(false)}
        allowedHosts={allowedHosts}
        defaultServer={defaultServer}
      />
      <EditChannel channel={editing} onClose={() => setEditing(null)} />
    </div>
  )
}

function ChannelRow({
  t,
  channel: c,
  onEdit,
}: {
  t: T
  channel: NotifyChannel
  onEdit: () => void
}) {
  const invalidate = useInvalidateNotify()
  const errorText = useDescribeError(notifyMessages)
  const test = useMutation(NotifyService.method.testNotifyChannel, { onSettled: invalidate })
  const update = useMutation(NotifyService.method.updateNotifyChannel, { onSettled: invalidate })
  const remove = useMutation(NotifyService.method.deleteNotifyChannel, { onSettled: invalidate })
  const { confirm, dialog } = useConfirm()
  const enabled = (update.isPending ? update.variables?.enabled : undefined) ?? c.enabled
  const failed = test.error ?? update.error
  const result = test.data
  const meta = [
    c.targetHint,
    c.quietStart != null && c.quietEnd != null
      ? t('channels.quiet', { from: toHHMM(c.quietStart), to: toHHMM(c.quietEnd) })
      : null,
    c.detail === Detail.MINIMAL ? t('channels.minimal') : null,
  ].filter(Boolean)
  return (
    <li className={s.item} data-testid={`notify-channel-${c.id}`}>
      <div className={s.itemMain}>
        <div className={s.itemTitle}>
          <b className={s.name}>{c.label}</b>
          <Chip tone="outline">
            {t(c.kind === ChannelKind.WEBHOOK ? 'kind.webhook' : 'kind.ntfy')}
          </Chip>
          {!enabled && <Chip tone="warn">{t('channels.off')}</Chip>}
          {c.lastError && (
            <span data-testid="notify-channel-error">
              <Chip tone="danger">{t('channels.lastError', { code: c.lastError })}</Chip>
            </span>
          )}
          {result && (
            <span role="status" data-testid="notify-test-result">
              <Chip tone={result.sent ? 'ok' : 'danger'}>
                {result.sent
                  ? t('channels.testSent')
                  : t('channels.testFailed', { code: result.code ?? '?' })}
              </Chip>
            </span>
          )}
        </div>
        <p className={s.meta}>{meta.join(' · ')}</p>
        <Switch
          isSelected={enabled}
          isDisabled={update.isPending}
          onChange={(on) =>
            update.mutate({
              id: c.id,
              label: c.label,
              enabled: on,
              detail: c.detail === Detail.UNSPECIFIED ? Detail.FULL : c.detail,
              ...(c.quietStart != null ? { quietStart: c.quietStart } : {}),
              ...(c.quietEnd != null ? { quietEnd: c.quietEnd } : {}),
            })
          }
          data-testid="notify-toggle"
        >
          {t('channels.enabled')}
        </Switch>
        {failed && (
          <p className={s.error} role="alert">
            {errorText(failed)}
          </p>
        )}
      </div>
      <div className={s.actions}>
        <Button
          size="sm"
          isDisabled={test.isPending || !enabled}
          onPress={() => test.mutate({ id: c.id })}
          data-testid="notify-test"
        >
          {t('channels.test')}
        </Button>
        <Button size="sm" variant="ghost" onPress={onEdit} data-testid="notify-edit">
          {t('channels.edit')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          isDisabled={remove.isPending}
          data-testid="notify-delete"
          onPress={() =>
            confirm({
              ...question(t('channels.confirmDelete', { label: c.label })),
              confirmLabel: t('channels.delete'),
              icon: <Icon name="trash" />,
              onConfirm: () => remove.mutateAsync({ id: c.id }),
            })
          }
        >
          {t('channels.delete')}
        </Button>
      </div>
      {dialog}
    </li>
  )
}

// ---- the drawers ----

interface QuietValues {
  quietOn: boolean
  quietStart: number | null
  quietEnd: number | null
}

interface NewValues extends QuietValues {
  kind: 'ntfy' | 'webhook'
  label: string
  detail: Detail
  ntfyServer: string
  ntfyTopic: string
  ntfyToken: string
  webhookUrl: string
  webhookSecret: string
}

interface EditValues extends QuietValues {
  label: string
  detail: Detail
}

function quietRequest(v: QuietValues) {
  const q = quietOf(v.quietOn, v.quietStart, v.quietEnd)
  return q ? { quietStart: q.start, quietEnd: q.end } : {}
}

const opt = (v: string) => (v.trim() === '' ? undefined : v.trim())

function newRequest(v: NewValues): MessageInitShape<typeof CreateNotifyChannelRequestSchema> {
  const ntfy = v.kind === 'ntfy'
  const server = opt(v.ntfyServer)
  const token = opt(v.ntfyToken)
  const secret = v.webhookSecret === '' ? undefined : v.webhookSecret
  return {
    kind: ntfy ? ChannelKind.NTFY : ChannelKind.WEBHOOK,
    label: v.label.trim(),
    detail: v.detail,
    ...quietRequest(v),
    ...(ntfy
      ? {
          ntfyTopic: v.ntfyTopic.trim(),
          ...(server ? { ntfyServer: server } : {}),
          ...(token ? { ntfyToken: token } : {}),
        }
      : { webhookUrl: v.webhookUrl.trim(), ...(secret ? { webhookSecret: secret } : {}) }),
  }
}

function useDetailOptions(t: T) {
  return [
    { id: Detail.FULL, label: t('form.detail.full') },
    { id: Detail.MINIMAL, label: t('form.detail.minimal') },
  ]
}

function AddChannel({
  open,
  onClose,
  allowedHosts,
  defaultServer,
}: {
  open: boolean
  onClose: () => void
  allowedHosts: readonly string[]
  defaultServer: string
}) {
  const t = useT(notifyMessages)
  const invalidate = useInvalidateNotify()
  const create = useMutation(NotifyService.method.createNotifyChannel)
  const f = useObligationForm({
    open,
    initial: (): NewValues => ({
      kind: 'ntfy',
      label: '',
      detail: Detail.FULL,
      ntfyServer: '',
      ntfyTopic: '',
      ntfyToken: '',
      webhookUrl: '',
      webhookSecret: '',
      quietOn: false,
      quietStart: null,
      quietEnd: null,
    }),
    schema: CreateNotifyChannelRequestSchema,
    toRequest: newRequest,
    send: async (req) => {
      await create.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    check: (v) => ({
      ntfyTopic: v.kind === 'ntfy' && !validNtfyTopic(v.ntfyTopic) ? t('form.badTopic') : undefined,
      webhookUrl:
        v.kind === 'webhook' && v.webhookUrl.trim() === '' ? t('form.needUrl') : undefined,
      quietEnd:
        quietOf(v.quietOn, v.quietStart, v.quietEnd) === undefined ? t('form.badQuiet') : undefined,
    }),
    errors: notifyMessages,
  })
  const { control } = f.form
  const kind = f.form.watch('kind')
  const detailOptions = useDetailOptions(t)
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('form.kind')}
      title={t('form.addTitle')}
      onSubmit={f.save}
      submitLabel={t('add.submit')}
      submitting={f.submitting}
      error={f.error}
      testId="notify-add-form"
    >
      <Controller
        control={control}
        name="kind"
        render={({ field }) => (
          <SegmentedControl
            label={t('add.kind')}
            value={field.value}
            onChange={field.onChange}
            options={[
              { value: 'ntfy', label: t('kind.ntfy') },
              { value: 'webhook', label: t('kind.webhook') },
            ]}
          />
        )}
      />
      <TextCtl
        control={control}
        name="label"
        label={t('add.label')}
        errors={f.errors}
        maxLength={80}
        testId="notify-add-label"
      />
      {kind === 'ntfy' ? (
        <>
          <TextCtl
            control={control}
            name="ntfyServer"
            label={t('add.server')}
            optional
            description={t('add.serverHint', { server: defaultServer })}
            errors={f.errors}
            testId="notify-add-server"
          />
          <TextCtl
            control={control}
            name="ntfyTopic"
            label={t('add.topic')}
            description={t('add.topicHint')}
            errors={f.errors}
            maxLength={64}
            mono
            testId="notify-add-topic"
          />
          <SecretCtl
            control={control}
            name="ntfyToken"
            label={t('add.token')}
            errors={f.errors}
            testId="notify-add-token"
          />
        </>
      ) : (
        <>
          <TextCtl
            control={control}
            name="webhookUrl"
            label={t('add.url')}
            errors={f.errors}
            maxLength={500}
            testId="notify-add-url"
          />
          <SecretCtl
            control={control}
            name="webhookSecret"
            label={t('add.secret')}
            errors={f.errors}
            testId="notify-add-secret"
          />
        </>
      )}
      <SelectCtl
        control={control}
        name="detail"
        label={t('form.detail')}
        errors={f.errors}
        options={detailOptions}
      />
      <QuietCtl t={t} control={control} errors={f.errors} testId="notify-add" />
      <p className={s.lead}>
        {t('add.hint')}{' '}
        {allowedHosts.length > 0
          ? t('add.allowed', { hosts: allowedHosts.join(', ') })
          : t('add.noHosts')}
      </p>
    </FormDrawer>
  )
}

function EditChannel({
  channel: c,
  onClose,
}: {
  channel: NotifyChannel | null
  onClose: () => void
}) {
  const t = useT(notifyMessages)
  const invalidate = useInvalidateNotify()
  const update = useMutation(NotifyService.method.updateNotifyChannel)
  const f = useObligationForm({
    open: c !== null,
    deps: [c?.id],
    initial: (): EditValues => ({
      label: c?.label ?? '',
      detail: c?.detail === Detail.MINIMAL ? Detail.MINIMAL : Detail.FULL,
      quietOn: c?.quietStart != null && c?.quietEnd != null,
      quietStart: c?.quietStart ?? null,
      quietEnd: c?.quietEnd ?? null,
    }),
    schema: UpdateNotifyChannelRequestSchema,
    toRequest: (v: EditValues): MessageInitShape<typeof UpdateNotifyChannelRequestSchema> => ({
      id: c?.id ?? '',
      label: v.label.trim(),
      enabled: c?.enabled ?? true,
      detail: v.detail,
      ...quietRequest(v),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    check: (v) => ({
      quietEnd:
        quietOf(v.quietOn, v.quietStart, v.quietEnd) === undefined ? t('form.badQuiet') : undefined,
    }),
    errors: notifyMessages,
  })
  const { control } = f.form
  const detailOptions = useDetailOptions(t)
  return (
    <FormDrawer
      open={c !== null}
      onClose={onClose}
      kind={t('form.kind')}
      title={t('form.editTitle', { label: c?.label ?? '' })}
      onSubmit={f.save}
      submitLabel={t('form.save')}
      submitting={f.submitting}
      error={f.error}
      testId="notify-edit-form"
    >
      <TextCtl
        control={control}
        name="label"
        label={t('add.label')}
        errors={f.errors}
        maxLength={80}
        testId="notify-edit-label"
      />
      {c && <p className={s.lead}>{t('form.target', { hint: c.targetHint })}</p>}
      <SelectCtl
        control={control}
        name="detail"
        label={t('form.detail')}
        errors={f.errors}
        options={detailOptions}
      />
      <QuietCtl t={t} control={control} errors={f.errors} testId="notify-edit" />
    </FormDrawer>
  )
}

// A write-only secret (an ntfy token, a webhook signing secret): typed once, never shown again.
function SecretCtl({
  control,
  name,
  label,
  errors,
  testId,
}: {
  control: Control<NewValues>
  name: 'ntfyToken' | 'webhookSecret'
  label: string
  errors: FieldErrors<NewValues>
  testId: string
}) {
  const rule = useRuleText()
  const { field } = useController({ control, name })
  return (
    <TextField
      label={label}
      optional
      type="password"
      autoComplete="off"
      maxLength={200}
      value={field.value}
      onChange={field.onChange}
      errorMessage={rule(errors[name]?.type)}
      data-testid={testId}
    />
  )
}

// The quiet hours of a channel: a switch, and while it is on the two times (22:00–07:00 when it is
// first switched on).
function QuietCtl<V extends QuietValues>({
  t,
  control,
  errors,
  testId,
}: {
  t: T
  control: Control<V>
  errors: FieldErrors<V>
  testId: string
}) {
  const c = control as unknown as Control<QuietValues>
  const on = useController({ control: c, name: 'quietOn' }).field
  const start = useController({ control: c, name: 'quietStart' }).field
  const end = useController({ control: c, name: 'quietEnd' }).field
  const bad = (errors as FieldErrors<QuietValues>).quietEnd?.message
  return (
    <>
      <Switch
        isSelected={on.value}
        description={t('form.quietHint')}
        onChange={(v) => {
          on.onChange(v)
          if (v && start.value == null && end.value == null) {
            start.onChange(QUIET_START)
            end.onChange(QUIET_END)
          }
        }}
        data-testid={`${testId}-quiet`}
      >
        {t('form.quiet')}
      </Switch>
      {on.value && (
        <FormRow>
          <TimeField
            label={t('form.quietFrom')}
            value={start.value}
            onChange={start.onChange}
            testId={`${testId}-quiet-from`}
          />
          <TimeField
            label={t('form.quietTo')}
            value={end.value}
            onChange={end.onChange}
            {...(bad ? { errorMessage: bad } : {})}
            testId={`${testId}-quiet-to`}
          />
        </FormRow>
      )}
    </>
  )
}
