import { useMutation, useQuery, useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { memberName, Role, setMe, useMe } from '../../app/me.ts'
import { ShellPrefsCard } from '../../app/ShellPrefsCard.tsx'
import { HistoryCard } from '../../components/history/index.ts'
import { IdentityService } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { Carrier, ShipmentService } from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import type { TFunction } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Avatar, toneAt } from '../../ui/kit/Avatar.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { DatePicker } from '../../ui/kit/DatePicker.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { NotificationsSection } from './cards/NotificationsCard.tsx'
import { HouseholdPersons } from './HouseholdPersons.tsx'
import { HouseholdSettings } from './HouseholdSettings.tsx'
import type { messages } from './i18n.ts'
import s from './settings.module.css'
import { SettingsSlots } from './slots.tsx'

type K = keyof (typeof messages)['ru']
export interface SectionProps {
  t: TFunction<K>
}

// A settings row (agents/settings.html .set-row): the label with its hint at the left, the
// control at the right; on a phone the control goes under the label.
function Row({
  label,
  hint,
  children,
  testId,
}: {
  label: ReactNode
  hint?: ReactNode
  children?: ReactNode
  testId?: string
}) {
  return (
    <div className={s.row} data-testid={testId}>
      <div className={s.rowLabel}>
        <span className={s.rowName}>{label}</span>
        {hint && <span className={s.rowHint}>{hint}</span>}
      </div>
      {children !== undefined && <div className={s.rowControl}>{children}</div>}
    </div>
  )
}

function Panel({ children }: { children: ReactNode }) {
  return <div className={s.panel}>{children}</div>
}

export function ProfileSection({ t }: SectionProps) {
  const me = useMe().data
  return (
    <Panel>
      <Row label={t('profile.name')} testId="settings-profile-name">
        <span className={s.value}>{me ? memberName(me) : '…'}</span>
      </Row>
      <Row label={t('profile.email')} testId="settings-profile-email">
        <span className={s.value}>{me?.email ?? '…'}</span>
      </Row>
      <Row label={t('profile.signIn')} hint={t('profile.signInHint')}>
        <Chip>{t('profile.sso')}</Chip>
      </Row>
      <Row label={t('profile.appearance')} hint={t('profile.appearanceHint')} />
    </Panel>
  )
}

// Members of the household; what each shares is chosen per record (Мои / Общие). The cards
// other modules add to the household (settings slots) follow the panel.
export function HouseholdSection({ t }: SectionProps) {
  const me = useMe().data
  const members = me?.household?.members ?? []
  return (
    <>
      <Panel>
        {members.map((m, i) => (
          <Row
            key={m.id}
            testId="settings-household-member"
            label={
              <span className={s.member}>
                <Avatar name={memberName(m)} tone={toneAt(i)} />
                {m.isMe ? t('household.you', { name: memberName(m) }) : memberName(m)}
              </span>
            }
            hint={m.role === Role.OWNER ? t('household.owner') : t('household.member')}
          />
        ))}
        <HouseholdPersons />
        <HistoryStart t={t} />
        <HouseholdSettings />
        <p className={s.note}>{t('household.sharing')}</p>
      </Panel>
      <SettingsSlots section="household" />
    </>
  )
}

const MIN_HISTORY_START = '2000-01-01'

// «Загружать данные начиная с»: a household setting either member changes. Mail and bank imports
// skip anything older; moving it earlier makes the server catch up on the gap, moving it later
// keeps what is already loaded.
function HistoryStart({ t }: SectionProps) {
  const transport = useTransport()
  const me = useMe()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const saved = me.data?.household?.historyStart ?? ''
  const [draft, setDraft] = useState<string | null>(null)
  const value = draft ?? saved
  const [movedEarlier, setMovedEarlier] = useState(false)
  const save = useMutation(IdentityService.method.updateHousehold, {
    onSuccess: (res, req) => {
      setMovedEarlier((req.historyStart ?? '') < saved)
      setDraft(null)
      setMe(queryClient, transport, res.me)
    },
  })
  const today = todayLocalIso()
  const valid = value >= MIN_HISTORY_START && value <= today
  return (
    <Row
      label={t('household.historyStart')}
      hint={
        <>
          {t('household.historyStartHint')}
          {save.isSuccess && movedEarlier && (
            <span className={s.status} role="status">
              {t('household.historyStartCatchUp')}
            </span>
          )}
          {save.isError && (
            <span className={s.error} role="alert">
              {errorText(save.error)}
            </span>
          )}
        </>
      }
      testId="settings-history-start"
    >
      <span className={s.inline}>
        <DatePicker
          aria-label={t('household.historyStart')}
          value={value}
          min={MIN_HISTORY_START}
          max={today}
          isDisabled={!me.data || save.isPending}
          onChange={(v) => setDraft(v)}
          data-testid="settings-history-start-input"
        />
        <Button
          isDisabled={!me.data || save.isPending || value === saved || !valid}
          onPress={() => save.mutate({ historyStart: value })}
          data-testid="settings-history-start-save"
        >
          {t('household.historyStartSave')}
        </Button>
      </span>
    </Row>
  )
}

// The connections: the cards of the modules that connect a source (settings slots: Google, Drive,
// PDF passwords, Calendar, banks, brokers), then the rows Settings itself knows.
export function ConnectionsSection({ t }: SectionProps) {
  return (
    <div className={s.stack} data-testid="settings-connections">
      <p className={s.note}>{t('connections.intro')}</p>
      <SettingsSlots section="connections" />
      <Panel>
        <Row label={t('datev.title')} hint={t('datev.text')} testId="settings-datev">
          <Chip>{t('datev.chip')}</Chip>
        </Row>
        <ParcelTracking t={t} />
      </Panel>
    </div>
  )
}

// Whether a carrier's API is configured (DHL) or parcels are read from mail only.
function ParcelTracking({ t }: SectionProps) {
  const carriers = useQuery(
    ShipmentService.method.listCarriers,
    {},
    { staleTime: Number.POSITIVE_INFINITY },
  )
  const list = carriers.data?.items ?? []
  const apiCarriers = list.filter((c) => c.apiTracking).map((c) => c.name)
  const mailCarriers = list
    .filter((c) => !c.apiTracking && c.id !== Carrier.OTHER)
    .map((c) => c.name)
  return (
    <Row
      label={t('parcels.title')}
      hint={
        carriers.data && (
          <>
            {apiCarriers.length > 0 && (
              <>{t('parcels.api', { carriers: apiCarriers.join(', ') })} · </>
            )}
            {t('parcels.mail', { carriers: mailCarriers.join(', ') })}
          </>
        )
      }
      testId="settings-parcels"
    >
      {carriers.data && (
        <Chip tone={apiCarriers.length > 0 ? 'ok' : 'neutral'}>
          {apiCarriers.length > 0 ? t('parcels.on') : t('parcels.noKey')}
        </Chip>
      )}
    </Row>
  )
}

export function NotificationsBody(_: SectionProps) {
  return (
    <Panel>
      <div className={s.inset}>
        <NotificationsSection />
      </div>
    </Panel>
  )
}

export function AssistantSection({ t }: SectionProps) {
  return (
    <Panel>
      <LLMFallback t={t} />
      <Row label={t('assistant.agents')} hint={t('assistant.agentsHint')}>
        <ButtonLink href="/system/agents" variant="ghost" data-testid="settings-to-agents">
          {t('assistant.open')}
          <Icon name="right" size={16} />
        </ButtonLink>
      </Row>
      <Row label={t('assistant.llmlog')} hint={t('assistant.llmlogHint')}>
        <ButtonLink href="/system/llm-log" variant="ghost" data-testid="settings-to-llmlog">
          {t('assistant.open')}
          <Icon name="right" size={16} />
        </ButtonLink>
      </Row>
    </Panel>
  )
}

// §9.3: the secondary LLM provider may see this member's private data only after they opt in; when
// on, their mail triage runs there first (the primary as backup) and other private data may fall
// back to it.
function LLMFallback({ t }: SectionProps) {
  const transport = useTransport()
  const me = useMe()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const save = useMutation(IdentityService.method.updateMe, {
    onSuccess: (res) => setMe(queryClient, transport, res.me),
  })
  const on = me.data?.llmFallbackPrivate ?? false
  return (
    <div className={s.row} data-testid="settings-llm-fallback">
      <div className={s.switchRow}>
        <Switch
          isSelected={on}
          isDisabled={!me.data || save.isPending}
          onChange={(v) => save.mutate({ llmFallbackPrivate: v })}
          description={t('llm.fallbackHint')}
          data-testid="settings-llm-fallback-toggle"
        >
          {t('llm.fallback')}
        </Switch>
        {save.isError && (
          <span className={s.error} role="alert">
            {errorText(save.error)}
          </span>
        )}
      </div>
    </div>
  )
}

export function ScreenSection(_: SectionProps) {
  return (
    <Panel>
      <div className={s.inset}>
        <ShellPrefsCard embedded />
      </div>
    </Panel>
  )
}

export function ChangesSection(_: SectionProps) {
  return <HistoryCard />
}

export function DataSection({ t }: SectionProps) {
  return (
    <Panel>
      <Row label={t('data.export')} hint={t('data.exportHint')}>
        <ButtonLink href="/system/export" variant="ghost" data-testid="settings-to-export">
          {t('data.exportOpen')}
          <Icon name="right" size={16} />
        </ButtonLink>
      </Row>
      <Row label={t('data.retention')} hint={t('data.retentionHint')}>
        <ButtonLink href="/system/retention" variant="ghost" data-testid="settings-to-retention">
          {t('data.retentionOpen')}
          <Icon name="right" size={16} />
        </ButtonLink>
      </Row>
    </Panel>
  )
}
