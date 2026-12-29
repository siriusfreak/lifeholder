import './CalendarSettingsCard.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { ConnectionIssue } from '../syshealth/ConnectionIssue.tsx'
import { SourceHealthLink } from '../syshealth/SourceHealthLink.tsx'
import {
  CalendarService,
  type CalendarSettings,
  connectionName,
  isConnected,
  WEEKDAYS,
} from './work.ts'
import { workMessages } from './workI18n.ts'
import { ConnectionChip, LoadState, type WorkT } from './workParts.tsx'

const DISTANCE_RE = /^\d{1,4}([.,]\d{1,2})?$/

// Settings card of the workday calendar: the default office weekdays, the commute distance and the
// «Lifeholder» calendar.
export function CalendarSettingsCard() {
  const t = useT(workMessages)
  const id = useId()
  const settings = useQuery(
    CalendarService.method.getCalendarSettings,
    {},
    {
      select: (r) => r.settings,
    },
  )
  return (
    <section className="card" aria-labelledby={`${id}-title`} data-testid="calendar-settings">
      <h2 id={`${id}-title`}>
        {t('calendar.title')}
        {settings.data && (
          <ConnectionChip t={t} connection={connectionName(settings.data.connection)} />
        )}
      </h2>
      <p className="muted small csc-intro">{t('calendar.intro')}</p>
      <LoadState t={t} query={settings} testId="calendar-settings">
        {(data) =>
          data && (
            <>
              {!isConnected(data.connection) && (
                <div className="notice" data-testid="calendar-conn-hint">
                  {t('conn.hint')}
                </div>
              )}
              <CalendarForm
                key={`${data.officeDays.join()}|${data.commuteKm}|${data.enabled}|${data.officeAddress}|${data.noOtherWorkplace}`}
                t={t}
                initial={data}
              />
              <CalendarStatus t={t} settings={data} />
            </>
          )
        }
      </LoadState>
    </section>
  )
}

/**
 * An office address is empty or names a street and house number: a comma-separated part with a
 * word and a number that is not a postcode with its city (mirrors calendar.ValidOfficeAddress).
 */
export function validOfficeAddress(address: string): boolean {
  if (address.trim() === '') return true
  return address.split(',').some((part) => {
    const words = part
      .toLowerCase()
      .split(/[^\p{L}\p{N}]+/u)
      .filter(Boolean)
    return (
      words.length >= 2 &&
      !/^\d{5}$/.test(words[0] ?? '') &&
      words.some((w) => /\p{L}/u.test(w)) &&
      words.some((w) => /\p{N}/u.test(w))
    )
  })
}

function CalendarForm({ t, initial }: { t: WorkT; initial: CalendarSettings }) {
  const queryClient = useQueryClient()
  const errorText = useDescribeError(workMessages)
  const [days, setDays] = useState<number[]>(initial.officeDays)
  const [km, setKm] = useState(initial.commuteKm === '0.0' ? '' : initial.commuteKm)
  const [enabled, setEnabled] = useState(initial.configured ? initial.enabled : true)
  const [address, setAddress] = useState(initial.officeAddress ?? '')
  const [noOther, setNoOther] = useState(initial.noOtherWorkplace)
  const kmValid = km.trim() === '' || DISTANCE_RE.test(km.trim())
  const addressValid = validOfficeAddress(address)
  // Office days change every count: the whole service refreshes.
  const save = useMutation(CalendarService.method.saveCalendarSettings, {
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: svcKey(CalendarService) }),
  })
  const toggle = (d: number) =>
    setDays((prev) =>
      prev.includes(d) ? prev.filter((x) => x !== d) : [...prev, d].sort((a, b) => a - b),
    )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (kmValid && addressValid)
      save.mutate({
        officeDays: days,
        commuteKm: km.trim() === '' ? '0' : km.trim(),
        enabled,
        officeAddress: address.trim(),
        noOtherWorkplace: noOther,
      })
  }
  return (
    <form className="form-grid" onSubmit={submit} data-testid="calendar-form">
      <div className="stack">
        <span>{t('calendar.officeDays')}</span>
        {/* biome-ignore lint/a11y/useSemanticElements: segmented control, see ScopeSwitcher. */}
        <div
          className="seg"
          role="group"
          aria-label={t('calendar.officeDays')}
          data-testid="calendar-office-days"
        >
          {WEEKDAYS.map((d) => (
            <button
              key={d}
              type="button"
              aria-pressed={days.includes(d)}
              data-testid={`calendar-day-${d}`}
              onClick={() => toggle(d)}
            >
              {t(`calendar.weekday.${d}`)}
            </button>
          ))}
        </div>
      </div>
      <label className="stack">
        <span>{t('calendar.distance')}</span>
        <input
          className="fld num"
          inputMode="decimal"
          value={km}
          placeholder="14"
          aria-invalid={!kmValid}
          data-testid="calendar-distance"
          onChange={(e) => setKm(e.target.value)}
        />
        {!kmValid && (
          <span className="muted xsmall" role="alert">
            {t('calendar.badDistance')}
          </span>
        )}
      </label>
      <label className="stack">
        <span>{t('calendar.officeAddress')}</span>
        <input
          className="fld"
          value={address}
          maxLength={300}
          placeholder={t('calendar.officeAddressPlaceholder')}
          aria-invalid={!addressValid}
          data-testid="calendar-office-address"
          onChange={(e) => setAddress(e.target.value)}
        />
        {!addressValid && (
          <span className="muted xsmall" role="alert">
            {t('calendar.badAddress')}
          </span>
        )}
        <span className="muted xsmall">{t('calendar.officeAddressHint')}</span>
      </label>
      <label className="field">
        <input
          type="checkbox"
          checked={noOther}
          data-testid="calendar-no-other-workplace"
          onChange={(e) => setNoOther(e.target.checked)}
        />
        <span>
          {t('calendar.noOtherWorkplace')}
          <span className="muted xsmall csc-hint">{t('calendar.noOtherWorkplaceHint')}</span>
        </span>
      </label>
      <label className="field">
        <input
          type="checkbox"
          checked={enabled}
          data-testid="calendar-enabled"
          onChange={(e) => setEnabled(e.target.checked)}
        />
        {t('form.on')}
      </label>
      <div className="form-actions csc-actions">
        <button
          type="submit"
          className="btn pri"
          disabled={save.isPending || !kmValid || !addressValid}
          data-testid="calendar-save"
        >
          {t('form.save')}
        </button>
        {save.isSuccess && <span className="chip teal">{t('form.saved')}</span>}
        {save.isError && (
          <span className="notice error" role="alert" data-testid="calendar-save-error">
            {errorText(save.error)}
          </span>
        )}
      </div>
    </form>
  )
}

function CalendarStatus({ t, settings }: { t: WorkT; settings: CalendarSettings }) {
  const errorText = useDescribeError(workMessages)
  const sync = useMutation(CalendarService.method.syncCalendar)
  if (!settings.configured) return null
  return (
    <>
      <div className="row" data-testid="calendar-status">
        <span className="grow small">
          {settings.lifeholderCalendar ? t('calendar.lifeholder') : t('calendar.lifeholderMissing')}
          <ConnectionIssue
            error={settings.lastError}
            synced={!!settings.lastSyncAt}
            testId="calendar-issue"
          />
          <SourceHealthLink source="calendar" />
        </span>
        <button
          type="button"
          className="btn"
          disabled={!settings.enabled || !isConnected(settings.connection) || sync.isPending}
          data-testid="calendar-sync"
          onClick={() => sync.mutate({})}
        >
          {sync.isSuccess ? t('sync.queued') : t('sync.now')}
        </button>
      </div>
      {sync.isError && (
        <div className="notice error" role="alert">
          {errorText(sync.error)}
        </div>
      )}
    </>
  )
}
