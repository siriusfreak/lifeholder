import { useMutation, useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useMemo, useState } from 'react'
import { Role, setMe, useMe } from '../../app/me.ts'
import type { Household } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { IdentityService } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { ComboBox } from '../../ui/kit/ComboBox.tsx'
import type { Option } from '../../ui/kit/ListBox.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import s from './settings.module.css'

// Where the household lives (ADR 0004 §4): country, region, time zone, currency, the language of
// members without one of their own, and the postal address. Every member sees them; only a member
// with the owner role changes them (the server refuses anyone else). The modules move over to
// these settings one by one; until then they follow the installation's configuration, which is
// what a household starts with.

export const householdMessages = defineMessages({
  en: {
    'where.title': 'Where the household lives',
    'where.hint':
      'Country and region set the holidays and deadlines, the time zone the calendar day, the address the place line of letters. Modules move over to these settings one by one and follow the installation’s configuration until then.',
    'where.ownerOnly': 'Only the owner can change them.',
    'where.edit': 'Change',
    'where.save': 'Save',
    'where.cancel': 'Cancel',
    'where.saved': 'Saved.',
    'field.country': 'Country',
    'field.region': 'Region',
    'field.regionHint':
      'An ISO 3166-2 code such as DE-BY for Bavaria; the country code for a country without regions.',
    'field.regionInvalid': 'A region of {country}: {country} or {country}-…',
    'field.timezone': 'Time zone',
    'field.currency': 'Currency',
    'field.locale': 'Default language',
    'field.localeHint': 'for members who have not chosen their own',
    'field.address': 'Address',
    'field.street': 'Street and number',
    'field.postalCode': 'Postal code',
    'field.postalCodeInvalid': 'Letters, digits, spaces and hyphens only',
    'field.locality': 'City or town',
    'value.none': 'not set',
  },
  lazy: import.meta.glob('./HouseholdSettings.[a-z][a-z].ts', { import: 'default' }),
})

// Countries offered in the list (Europe); the household's own is always in it, and the server
// accepts any ISO 3166-1 country.
const COUNTRIES: readonly string[] =
  'AT BE BG CH CY CZ DE DK EE ES FI FR GB GR HR HU IE IS IT LI LT LU LV MT NL NO PL PT RO SE SI SK'.split(
    ' ',
  )

const CURRENCIES: readonly string[] = 'EUR CHF GBP USD PLN CZK SEK DKK NOK HUF RON'.split(' ')

// The UI languages there are, by their own names.
const LANGUAGES: readonly Option[] = [
  { id: 'en', label: 'English' },
  { id: 'ru', label: 'Русский' },
]

const REGION = /^[A-Z]{2}(-[A-Z0-9]{1,3})?$/
const POSTAL_CODE = /^[A-Za-z0-9][A-Za-z0-9 -]{0,15}$/

// The name of a country or currency in the UI language, the code when the browser has none.
function displayName(type: 'region' | 'currency', code: string, locale: string): string {
  if (!code) return ''
  try {
    return new Intl.DisplayNames([locale], { type }).of(code) ?? code
  } catch {
    return code
  }
}

function withCurrent(codes: readonly string[], current: string): string[] {
  return current && !codes.includes(current) ? [current, ...codes] : [...codes]
}

function zones(current: string): string[] {
  const all = typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : []
  return withCurrent(all, current)
}

interface Draft {
  country: string
  region: string
  timezone: string
  currency: string
  localeDefault: string
  street: string
  postalCode: string
  locality: string
}

function draftOf(h: Household | undefined): Draft {
  return {
    country: h?.country ?? '',
    region: h?.region ?? '',
    timezone: h?.timezone ?? '',
    currency: h?.currency ?? '',
    localeDefault: h?.localeDefault ?? '',
    street: h?.address?.street ?? '',
    postalCode: h?.address?.postalCode ?? '',
    locality: h?.address?.locality ?? '',
  }
}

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

export function HouseholdSettings() {
  const t = useT(householdMessages)
  const { locale } = useLocale()
  const me = useMe().data
  const household = me?.household
  const isOwner = me?.role === Role.OWNER
  const [draft, setDraft] = useState<Draft | null>(null)
  const [saved, setSaved] = useState(false)

  const name = (code: string) => {
    const n = displayName('region', code, locale)
    return n && n !== code ? `${n} (${code})` : code
  }
  const address = [
    household?.address?.street,
    [household?.address?.postalCode, household?.address?.locality].filter(Boolean).join(' '),
  ]
    .filter(Boolean)
    .join(', ')
  const language = LANGUAGES.find((l) => l.id === household?.localeDefault)?.label

  return (
    <>
      <Row
        label={t('where.title')}
        hint={
          <>
            {t('where.hint')}
            {!isOwner && <span>{t('where.ownerOnly')}</span>}
            {saved && !draft && (
              <span className={s.status} role="status">
                {t('where.saved')}
              </span>
            )}
          </>
        }
        testId="settings-household-where"
      >
        {isOwner && !draft && (
          <Button
            variant="ghost"
            isDisabled={!household}
            onPress={() => {
              setSaved(false)
              setDraft(draftOf(household))
            }}
            data-testid="settings-household-edit"
          >
            {t('where.edit')}
          </Button>
        )}
      </Row>
      {draft ? (
        <HouseholdForm
          draft={draft}
          setDraft={setDraft}
          onSaved={() => {
            setDraft(null)
            setSaved(true)
          }}
        />
      ) : (
        <>
          <Row label={t('field.country')} testId="settings-household-country">
            <span className={s.value}>{household?.country ? name(household.country) : '…'}</span>
          </Row>
          <Row label={t('field.region')} testId="settings-household-region">
            <span className={s.value}>{household?.region || '…'}</span>
          </Row>
          <Row label={t('field.timezone')} testId="settings-household-timezone">
            <span className={s.value}>{household?.timezone || '…'}</span>
          </Row>
          <Row label={t('field.currency')} testId="settings-household-currency">
            <span className={s.value}>{household?.currency || '…'}</span>
          </Row>
          <Row
            label={t('field.locale')}
            hint={t('field.localeHint')}
            testId="settings-household-locale"
          >
            <span className={s.value}>{language ?? (household?.localeDefault || '…')}</span>
          </Row>
          <Row label={t('field.address')} testId="settings-household-address">
            <span className={s.value}>{address || t('value.none')}</span>
          </Row>
        </>
      )}
    </>
  )
}

function HouseholdForm({
  draft,
  setDraft,
  onSaved,
}: {
  draft: Draft
  setDraft: (d: Draft | null) => void
  onSaved: () => void
}) {
  const t = useT(householdMessages)
  const { locale } = useLocale()
  const transport = useTransport()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const save = useMutation(IdentityService.method.updateHousehold, {
    onSuccess: (res) => {
      setMe(queryClient, transport, res.me)
      onSaved()
    },
  })
  const set = (patch: Partial<Draft>) => setDraft({ ...draft, ...patch })

  const countries = useMemo(
    () =>
      withCurrent(COUNTRIES, draft.country)
        .map((c) => ({ id: c, label: displayName('region', c, locale) || c }))
        .sort((a, b) => a.label.localeCompare(b.label, locale)),
    [draft.country, locale],
  )
  const currencies = useMemo(
    () =>
      withCurrent(CURRENCIES, draft.currency).map((c) => {
        const n = displayName('currency', c, locale)
        return { id: c, label: n && n !== c ? `${c} · ${n}` : c }
      }),
    [draft.currency, locale],
  )
  const timezones = useMemo(
    () => zones(draft.timezone).map((z) => ({ id: z, label: z })),
    [draft.timezone],
  )

  const regionOk = REGION.test(draft.region) && draft.region.slice(0, 2) === draft.country
  const postalOk = draft.postalCode.trim() === '' || POSTAL_CODE.test(draft.postalCode.trim())
  const complete = draft.country !== '' && draft.timezone !== '' && draft.currency !== ''
  const canSave = complete && regionOk && postalOk && !save.isPending

  return (
    <div className={s.row} data-testid="settings-household-form">
      <div className={s.switchRow}>
        <Select
          label={t('field.country')}
          options={countries}
          value={draft.country || null}
          onChange={(c) => {
            const country = c ?? ''
            // A region of another country does not go along: the country's own code instead.
            set({
              country,
              region: draft.region.slice(0, 2) === country ? draft.region : country,
            })
          }}
          data-testid="settings-household-country-input"
        />
        <TextField
          label={t('field.region')}
          description={t('field.regionHint')}
          mono
          maxLength={6}
          value={draft.region}
          onChange={(v) => set({ region: v.trim().toUpperCase() })}
          {...(regionOk || draft.region === ''
            ? {}
            : { errorMessage: t('field.regionInvalid', { country: draft.country }) })}
          data-testid="settings-household-region-input"
        />
        <ComboBox
          label={t('field.timezone')}
          options={timezones}
          value={draft.timezone || null}
          onChange={(z) => {
            if (z) set({ timezone: z })
          }}
          data-testid="settings-household-timezone-input"
        />
        <Select
          label={t('field.currency')}
          options={currencies}
          value={draft.currency || null}
          onChange={(c) => set({ currency: c ?? '' })}
          data-testid="settings-household-currency-input"
        />
        <Select
          label={t('field.locale')}
          description={t('field.localeHint')}
          options={LANGUAGES}
          value={draft.localeDefault || null}
          onChange={(l) => set({ localeDefault: l ?? '' })}
          data-testid="settings-household-locale-input"
        />
        <TextField
          label={t('field.street')}
          optional
          maxLength={200}
          value={draft.street}
          onChange={(v) => set({ street: v })}
          data-testid="settings-household-street-input"
        />
        <TextField
          label={t('field.postalCode')}
          optional
          maxLength={16}
          value={draft.postalCode}
          onChange={(v) => set({ postalCode: v })}
          {...(postalOk ? {} : { errorMessage: t('field.postalCodeInvalid') })}
          data-testid="settings-household-postal-code-input"
        />
        <TextField
          label={t('field.locality')}
          optional
          maxLength={100}
          value={draft.locality}
          onChange={(v) => set({ locality: v })}
          data-testid="settings-household-locality-input"
        />
        {save.isError && (
          <span className={s.error} role="alert">
            {errorText(save.error)}
          </span>
        )}
        <span className={s.inline}>
          <Button
            variant="ghost"
            isDisabled={save.isPending}
            onPress={() => setDraft(null)}
            data-testid="settings-household-cancel"
          >
            {t('where.cancel')}
          </Button>
          <Button
            variant="pri"
            isDisabled={!canSave}
            onPress={() =>
              save.mutate({
                country: draft.country,
                region: draft.region,
                timezone: draft.timezone,
                currency: draft.currency,
                ...(draft.localeDefault ? { localeDefault: draft.localeDefault } : {}),
                address: {
                  street: draft.street.trim(),
                  postalCode: draft.postalCode.trim(),
                  locality: draft.locality.trim(),
                },
              })
            }
            data-testid="settings-household-save"
          >
            {t('where.save')}
          </Button>
        </span>
      </div>
    </div>
  )
}
