import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Drawer, useViewportWidth } from '../../ui/Drawer.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { DateField } from '../../ui/kit/DatePicker.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { messages } from './i18n.ts'
import { useHouseholdMembers } from './members.ts'
import { type RundfunkFinding, TaskService, type Template, type TemplateChange } from './queries.ts'
import { describeRecurrence } from './RecurrencePicker.tsx'
import { recurrenceOf } from './recurrence.ts'
import type { T } from './rows.ts'
import s from './tasks.module.css'

const TEMPLATE_KEYS = [
  'smoke_alarms',
  'descaling',
  'bike_service',
  'elster_cert',
  'schufa',
  'rundfunk_check',
  'dental_bonusheft',
] as const
type TemplateKey = (typeof TEMPLATE_KEYS)[number]

const isKnown = (key: string): key is TemplateKey =>
  (TEMPLATE_KEYS as readonly string[]).includes(key)

// «Бумаги и дела → ⚙ Настроить» on «Дела и сроки» (?configure=templates): the opt-in pack of
// recurring tasks — smoke alarms, descaling, the ELSTER certificate, SCHUFA, the Rundfunkbeitrag
// check, the dentist's Bonusheft. A shared template is one for the household, a private one its
// owner's only.
export default function ConfigureDrawer({ onClose }: { onClose: () => void }) {
  const t = useT(messages)
  const id = useId()
  const phone = useViewportWidth() <= 760
  const errorText = useDescribeError()
  const qc = useQueryClient()
  const members = useHouseholdMembers()
  const q = useQuery(TaskService.method.listTemplates, {})
  const set = useMutation(TaskService.method.setTemplate, {
    onSettled: () => void qc.invalidateQueries({ queryKey: svcKey(TaskService) }),
  })
  return (
    <Drawer
      open
      onClose={onClose}
      labelledBy={id}
      side={phone ? 'bottom' : 'right'}
      mode="overlay"
      width={520}
      testId="tasks-configure"
      header={
        <h2 id={id} className={s.drawerTitle}>
          {t('cfg.title')}
        </h2>
      }
    >
      <div className={s.tab} data-testid="templates">
        <h3 className={s.secTitle}>{t('tpl.title')}</h3>
        <p className={s.muted}>{t('tpl.lead')}</p>
        {q.isPending ? (
          <Skeleton rows={4} label={t('loading')} />
        ) : q.isError ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <ul className={s.plain}>
            {q.data.items.map((tpl) => (
              <TemplateRow
                key={tpl.key}
                t={t}
                tpl={tpl}
                by={members.name(tpl.enabledByMemberId) ?? t('partner')}
                busy={set.isPending}
                onSet={(change) => set.mutate({ ...change, key: tpl.key })}
              />
            ))}
          </ul>
        )}
        {set.isError && (
          <p className={s.error} role="alert">
            {t('failed', { reason: errorText(set.error) })}
          </p>
        )}
      </div>
    </Drawer>
  )
}

function TemplateRow({
  t,
  tpl,
  by,
  busy,
  onSet,
}: {
  t: T
  tpl: Template
  // Who switched a household template on, by name.
  by: string
  busy: boolean
  onSet: (c: TemplateChange) => void
}) {
  const { fmt } = useLocale()
  const [cert, setCert] = useState(tpl.certExpiresOn ?? '')
  if (!isKnown(tpl.key)) return null
  const recur = recurrenceOf(tpl)
  const schedule = tpl.needsCertDate
    ? t('tpl.elsterSchedule')
    : recur
      ? describeRecurrence(t, recur)
      : ''
  const next = tpl.next?.due
  const certChanged = cert !== '' && cert !== (tpl.certExpiresOn ?? '')
  return (
    <li className={s.tpl} data-testid={`tpl-${tpl.key}`}>
      <div className={s.grow}>
        <strong>{t(`tpl.${tpl.key}.title`)}</strong>
        <p className={s.muted}>{t(`tpl.${tpl.key}.hint`)}</p>
        <div className={s.chips}>
          <Chip tone={tpl.shared ? 'neutral' : 'private'}>
            {tpl.shared ? t('tpl.shared') : t('tpl.private')}
          </Chip>
          {schedule && <Chip tone="outline">↻ {schedule}</Chip>}
          {tpl.enabled && next && (
            <Chip tone="date">{t('tpl.next', { date: fmt.date(next) })}</Chip>
          )}
          {tpl.enabled && tpl.shared && !tpl.enabledByMe && (
            <Chip>{t('tpl.byPartner', { name: by })}</Chip>
          )}
        </div>
        {tpl.needsCertDate && (
          <DateField
            label={t('tpl.certLabel')}
            value={cert}
            onChange={setCert}
            data-testid="tpl-cert"
          />
        )}
        {tpl.rundfunk && <Rundfunk t={t} f={tpl.rundfunk} />}
      </div>
      <div className={s.actions}>
        {tpl.needsCertDate && tpl.enabled && certChanged && (
          <Button
            size="sm"
            isDisabled={busy}
            onPress={() => onSet({ enabled: true, certExpiresOn: cert })}
            data-testid="tpl-save"
          >
            {t('tpl.save')}
          </Button>
        )}
        {tpl.enabled ? (
          <Button
            size="sm"
            isDisabled={busy}
            onPress={() => onSet({ enabled: false })}
            data-testid="tpl-off"
          >
            {t('tpl.off')}
          </Button>
        ) : (
          <Button
            size="sm"
            variant="pri"
            isDisabled={busy || (tpl.needsCertDate && cert === '')}
            onPress={() =>
              onSet(tpl.needsCertDate ? { enabled: true, certExpiresOn: cert } : { enabled: true })
            }
            data-testid="tpl-on"
          >
            {t('tpl.on')}
          </Button>
        )}
      </div>
    </li>
  )
}

function Rundfunk({ t, f }: { t: T; f: RundfunkFinding }) {
  const numbers = f.numbers.length > 0 ? t('rundfunk.numbers', { list: f.numbers.join(', ') }) : ''
  if (f.double) {
    return (
      <p className={s.error} role="alert" data-testid="rundfunk-double">
        {t('rundfunk.double', { debits: f.debits, accounts: f.accounts, numbers })}
      </p>
    )
  }
  return (
    <p className={s.muted} data-testid="rundfunk-ok">
      {f.debits > 0 ? t('rundfunk.ok', { debits: f.debits }) : t('rundfunk.none')}
    </p>
  )
}
