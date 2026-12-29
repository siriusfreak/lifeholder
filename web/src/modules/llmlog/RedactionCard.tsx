import { create } from '@bufbuild/protobuf'
import {
  createConnectQueryKey,
  useMutation,
  useQuery,
  useTransport,
} from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { GetRedactionSettingsResponseSchema } from '../../gen/lifeholder/llmlog/v1/llmlog_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { classLabel, taskLabel } from './labels.ts'
import s from './llmlog.module.css'
import { CLASSES, className, LlmLogService, type RedactionClass, type Settings } from './queries.ts'

// «Скрывать перед отправкой в LLM» (§9.62): one switch per class, on by default, each applied at
// once. It lives only on «Что видели модели» (PLAN §3 stage 8: redaction in one place).
export function RedactionCard() {
  const t = useT(messages)
  const errorText = useDescribeError()
  const transport = useTransport()
  const queryClient = useQueryClient()
  const q = useQuery(LlmLogService.method.getRedactionSettings, {})
  const key = createConnectQueryKey({
    schema: LlmLogService.method.getRedactionSettings,
    input: {},
    transport,
    cardinality: 'finite',
  })
  const save = useMutation(LlmLogService.method.putRedactionSettings, {
    onSuccess: (res) =>
      queryClient.setQueryData(
        key,
        create(GetRedactionSettingsResponseSchema, res.settings ? { settings: res.settings } : {}),
      ),
  })
  const settings: Settings | undefined = q.data?.settings
  const classes = settings?.classes.length
    ? settings.classes
    : CLASSES.map((c) => ({ class: c, masked: true }))
  const disabled = classes.filter((c) => !c.masked).map((c) => c.class)
  const toggle = (c: RedactionClass, masked: boolean) =>
    save.mutate({ disabled: masked ? [...disabled, c] : disabled.filter((x) => x !== c) })
  return (
    <div data-testid="llm-redaction">
      <Card title={t('settings.title')}>
        <div className={s.stack}>
          <p className={s.muted}>{t('settings.lead')}</p>
          {q.isError && (
            <p className={s.error} role="alert">
              {t('error', { reason: errorText(q.error) })}
            </p>
          )}
          {save.isError && (
            <p className={s.error} role="alert">
              {t('failed', { reason: errorText(save.error) })}
            </p>
          )}
          <div className={s.switches}>
            {classes.map((c) => (
              <div key={c.class} data-testid={`llm-class-${className(c.class)}`}>
                <Switch
                  isSelected={c.masked}
                  isDisabled={!q.data || save.isPending}
                  onChange={() => toggle(c.class, c.masked)}
                  description={
                    <>
                      <span className={s.state}>
                        {c.masked ? t('settings.on') : t('settings.off')}
                      </span>
                      {' · '}
                      {t(`class.${className(c.class)}.hint`)}
                    </>
                  }
                  data-testid={`llm-class-toggle-${className(c.class)}`}
                >
                  {classLabel(t, c.class)}
                </Switch>
              </div>
            ))}
          </div>
          {(settings?.taskKeeps ?? []).map((k) => (
            <p key={k.task} className={s.muted} data-testid="llm-task-keep">
              {t('settings.keeps', {
                task: taskLabel(t, k.task),
                classes: k.classes.map((c) => classLabel(t, c)).join(', '),
              })}{' '}
              {t('settings.keepsWhy')}
            </p>
          ))}
          <p className={s.muted}>{t('settings.files')}</p>
        </div>
      </Card>
    </div>
  )
}
