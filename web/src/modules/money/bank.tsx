import './bank.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useId, useMemo, useState } from 'react'
import { enumName } from '../../api/restShape.ts'
import { useMe } from '../../app/me.ts'
import { BankService, LinkAttemptStatusSchema } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { BANK_COUNTRIES, type Bank, type BankStatus, type LinkStart } from './financeApi.ts'
import type { T } from './shared.tsx'
import { useErrorText } from './shared.tsx'

// Enable Banking linking (§9.6). Starting a link only produces the bank's URL: the person opens
// it on a device that can come back to lifeholder (on a private install: its network or VPN), so
// the page shows the link with a copy button instead of redirecting at once.

export function useBankStatus() {
  return useQuery(BankService.method.getBankStatus, {})
}

interface LinkInput {
  bank: string
  country: string
  retryOf?: string
  credentials?: Record<string, string>
}

export function useStartLink() {
  const start = useMutation(BankService.method.startBankLink)
  // Only what callers use: a spread would hand out mutateAsync and friends taking the RPC's own
  // request, past the conversion below.
  return {
    isPending: start.isPending,
    isError: start.isError,
    error: start.error,
    data: start.data,
    mutate: ({ bank, country, retryOf, credentials }: LinkInput) =>
      start.mutate({
        bankName: bank,
        country,
        retryOf: retryOf || undefined,
        credentials: credentials ?? {},
      }),
  }
}

// The bank list of a country (cached for an hour: it changes rarely and the API counts calls).
function useBanks(country: string, enabled: boolean) {
  const q = useQuery(
    BankService.method.listBanks,
    { country },
    {
      enabled,
      staleTime: 60 * 60 * 1000,
    },
  )
  return { ...q, data: q.data?.banks }
}

const attemptStatus = (s: number) => enumName(LinkAttemptStatusSchema, s)

// The picker's country is remembered per browser (a convenience); when nothing is stored it is the
// household's country (a Dutch household sees Dutch banks), DE when Enable Banking does not serve it.
const COUNTRY_KEY = 'lifeholder.bank.country'

function storedCountry(): string | undefined {
  try {
    const v = window.localStorage.getItem(COUNTRY_KEY)
    return v && BANK_COUNTRIES.includes(v) ? v : undefined
  } catch {
    return undefined
  }
}

export function defaultBankCountry(household: string | undefined): string {
  const c = household?.toUpperCase()
  return c && BANK_COUNTRIES.includes(c) ? c : 'DE'
}

function storeCountry(v: string) {
  try {
    window.localStorage.setItem(COUNTRY_KEY, v)
  } catch {
    // Private windows and blocked storage: the choice just is not remembered.
  }
}

// Inputs for what a bank asks before the redirect (some ask for a login name). Values live in state
// only until the link starts; they go to the API once and are never stored.
function CredentialFields({
  t,
  bank,
  values,
  onChange,
}: {
  t: T
  bank: Bank
  values: Record<string, string>
  onChange: (v: Record<string, string>) => void
}) {
  const id = useId()
  const creds = bank.credentials ?? []
  if (creds.length === 0) return null
  return (
    <fieldset className="bank-creds" data-testid="bank-credentials">
      <legend className="small">{t('bank.credentials')}</legend>
      {creds.map((c) => (
        <label key={c.name} className="field" htmlFor={`${id}-${c.name}`}>
          {c.title}
          {c.required ? ' *' : ''}
          <input
            id={`${id}-${c.name}`}
            className="fld"
            autoComplete="username"
            required={c.required}
            value={values[c.name] ?? ''}
            data-testid={`bank-credential-${c.name}`}
            onChange={(e) => onChange({ ...values, [c.name]: e.target.value })}
          />
          {c.description && <span className="muted xsmall">{c.description}</span>}
        </label>
      ))}
      <p className="muted xsmall bank-flush">{t('bank.credentialsHint')}</p>
    </fieldset>
  )
}

// Every required credential is filled in.
function credentialsReady(bank: Bank | undefined, values: Record<string, string>): boolean {
  return (bank?.credentials ?? []).every((c) => !c.required || (values[c.name] ?? '').trim() !== '')
}

function credentialsOf(bank: Bank | undefined, values: Record<string, string>) {
  const out: Record<string, string> = {}
  for (const c of bank?.credentials ?? []) {
    const v = (values[c.name] ?? '').trim()
    if (v) out[c.name] = v
  }
  return out
}

export function LinkReady({ t, link }: { t: T; link: LinkStart }) {
  const [copied, setCopied] = useState(false)
  return (
    <div className="notice bank-column" data-testid="bank-link-ready">
      <span>{t('bank.vpnHint')}</span>
      <div className="money-actions">
        <a className="btn pri" href={link.url} rel="noopener noreferrer" data-testid="bank-open">
          {t('bank.openBank')}
        </a>
        {typeof navigator !== 'undefined' && navigator.clipboard && (
          <button
            type="button"
            className="btn"
            onClick={() => {
              void navigator.clipboard.writeText(link.url).then(() => setCopied(true))
            }}
          >
            {copied ? t('bank.copied') : t('bank.copy')}
          </button>
        )}
      </div>
    </div>
  )
}

// Outcome of the bank redirect (?link=<attempt> or ?link_error=…) on the accounts page.
export function LinkOutcome({
  t,
  attemptId,
  linkError,
  status,
}: {
  t: T
  attemptId: string | null
  linkError: string | null
  status: BankStatus | undefined
}) {
  const start = useStartLink()
  const errorText = useErrorText(t)
  const [creds, setCreds] = useState<Record<string, string>>({})
  const failed = status?.links.find(
    (l) => l.id === attemptId && attemptStatus(l.status) === 'failed',
  )
  const banks = useBanks(failed?.country ?? 'DE', Boolean(failed))
  if (linkError) {
    return (
      <div className="notice error" role="alert" data-testid="bank-link-outcome">
        {t('bank.invalidState')}
      </div>
    )
  }
  if (!attemptId || !status) return null
  const a = status.links.find((l) => l.id === attemptId)
  if (!a) {
    return (
      <div className="notice" role="status" data-testid="bank-link-outcome">
        {t('bank.linkDone')}
      </div>
    )
  }
  const state = attemptStatus(a.status)
  if (state === 'pending' || state === 'authorized') {
    return (
      <div className="notice" role="status" data-testid="bank-link-outcome">
        {state === 'authorized' ? t('bank.linkPending') : t('bank.linkWaiting')}
      </div>
    )
  }
  const reasonKey =
    a.error === 'bank_denied' ||
    a.error === 'expired' ||
    a.error === 'exchange_failed' ||
    a.error === 'not_linked_in_panel'
      ? (`linkError.${a.error}` as const)
      : 'linkError.unknown'
  // A bank that asks for login data gets it again for the retry.
  const bank = banks.data?.find((b) => b.name === a.bankName)
  return (
    <div data-testid="bank-link-outcome">
      <div className="notice error" role="alert">
        <span className="grow">
          {t('bank.linkFailed', { bank: a.bankName, reason: t(reasonKey) })}
        </span>
        <button
          type="button"
          className="btn"
          disabled={start.isPending || !credentialsReady(bank, creds)}
          data-testid="bank-retry"
          onClick={() =>
            start.mutate({
              bank: a.bankName,
              country: a.country,
              retryOf: a.id,
              credentials: credentialsOf(bank, creds),
            })
          }
        >
          {t('bank.retry')}
        </button>
      </div>
      {bank && <CredentialFields t={t} bank={bank} values={creds} onChange={setCreds} />}
      {start.data && <LinkReady t={t} link={start.data} />}
      {start.isError && (
        <div className="notice error" role="alert">
          {errorText(start.error)}
        </div>
      )}
    </div>
  )
}

// «Продлить»: links the same bank again; a bank that asks for login data shows its fields first.
export function RenewButton({ t, bankName, country }: { t: T; bankName: string; country: string }) {
  const renew = useStartLink()
  const errorText = useErrorText(t)
  const [open, setOpen] = useState(false)
  const [creds, setCreds] = useState<Record<string, string>>({})
  const banks = useBanks(country, true)
  const bank = banks.data?.find((b) => b.name === bankName)
  const needs = (bank?.credentials ?? []).length > 0
  return (
    <>
      <button
        type="button"
        className="btn pri"
        disabled={renew.isPending || (open && !credentialsReady(bank, creds))}
        data-testid="bank-renew"
        onClick={() => {
          if (needs && !open) {
            setOpen(true)
            return
          }
          renew.mutate({ bank: bankName, country, credentials: credentialsOf(bank, creds) })
        }}
      >
        {t('bank.renew')}
      </button>
      {open && bank && (
        <div className="bank-full">
          <CredentialFields t={t} bank={bank} values={creds} onChange={setCreds} />
        </div>
      )}
      {renew.data && (
        <div className="bank-full">
          <LinkReady t={t} link={renew.data} />
        </div>
      )}
      {renew.isError && (
        <div className="notice error bank-full" role="alert">
          {errorText(renew.error)}
        </div>
      )}
    </>
  )
}

// Bank picker + connect button: country (remembered), bank, the bank's login fields, beta badge.
// embedded: inside another card (Settings), without its own card frame.
export function BankConnect({ t, embedded = false }: { t: T; embedded?: boolean }) {
  const status = useBankStatus()
  const errorText = useErrorText(t)
  const home = useMe().data?.household?.country
  const [chosen, setCountry] = useState(storedCountry)
  const country = chosen ?? defaultBankCountry(home)
  const [filter, setFilter] = useState('')
  const [bank, setBank] = useState('')
  const [creds, setCreds] = useState<Record<string, string>>({})
  const configured = status.data?.configured === true
  const banks = useBanks(country, configured)
  const start = useStartLink()
  // Enable Banking returns banks in its own order; sort them German-style (Ä with A, case-insensitive).
  const sorted = useMemo(
    () =>
      [...(banks.data ?? [])].sort((a, b) =>
        a.name.localeCompare(b.name, 'de', { sensitivity: 'base' }),
      ),
    [banks.data],
  )
  const needle = filter.trim().toLocaleLowerCase('de')
  const shown = needle
    ? sorted.filter((b) => b.name.toLocaleLowerCase('de').includes(needle))
    : sorted
  // One match: pick it. A filter that hides the picked bank: drop the pick, so Connect never
  // links a bank the list no longer shows.
  const only = shown.length === 1 ? shown[0]?.name : undefined
  const picked = only ?? (shown.some((b) => b.name === bank) ? bank : '')
  const pickedBank = shown.find((b) => b.name === picked)
  const ready = Boolean(picked) && credentialsReady(pickedBank, creds)
  const titleId = useId()
  const Frame = embedded ? 'div' : 'section'
  return (
    <Frame
      className={embedded ? undefined : 'card'}
      aria-labelledby={titleId}
      data-testid="bank-connect"
    >
      {embedded ? (
        <h3 id={titleId} className="small bank-embedded-title">
          {t('bank.title')}
        </h3>
      ) : (
        <h2 id={titleId}>{t('bank.title')}</h2>
      )}
      <p className="muted small bank-flush-top">{t('bank.subtitle')}</p>
      {status.isSuccess && !configured ? (
        <p className="muted small bank-flush" data-testid="bank-not-configured">
          {t('bank.notConfigured')}
        </p>
      ) : (
        <>
          <div className="money-actions">
            <select
              className="fld"
              aria-label={t('bank.country')}
              title={t('bank.country')}
              value={country}
              data-testid="bank-country"
              onChange={(e) => {
                setCountry(e.target.value)
                storeCountry(e.target.value)
                setBank('')
                setCreds({})
              }}
            >
              {BANK_COUNTRIES.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </select>
            <input
              className="fld"
              type="search"
              placeholder={t('bank.search')}
              aria-label={t('bank.search')}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
            <select
              className="fld"
              aria-label={t('bank.choose')}
              value={picked}
              data-testid="bank-select"
              onChange={(e) => {
                setBank(e.target.value)
                setCreds({})
              }}
            >
              <option value="">{t('bank.choose')}…</option>
              {shown.map((b) => (
                <option key={b.name} value={b.name}>
                  {b.name}
                  {b.beta ? ` (${t('bank.beta')})` : ''}
                </option>
              ))}
            </select>
            <button
              type="button"
              className="btn pri"
              disabled={!ready || start.isPending}
              data-testid="bank-connect-button"
              onClick={() =>
                start.mutate({
                  bank: picked,
                  country,
                  credentials: credentialsOf(pickedBank, creds),
                })
              }
            >
              {start.isPending ? t('bank.connecting') : t('bank.connect')}
            </button>
          </div>
          {pickedBank?.beta && (
            <p className="xsmall" data-testid="bank-beta">
              <span className="chip amber">{t('bank.beta')}</span> {t('bank.betaHint')}
            </p>
          )}
          {pickedBank && (
            <CredentialFields t={t} bank={pickedBank} values={creds} onChange={setCreds} />
          )}
          <p className="muted xsmall">{t('bank.vpnHint')}</p>
          <p className="muted xsmall" data-testid="bank-panel-hint">
            {t('bank.panelHint')} {t('bank.countryHint')}
          </p>
          {banks.isError && (
            <div className="notice error" role="alert">
              {t('bank.loadFailed', { reason: errorText(banks.error) })}
            </div>
          )}
          {start.data && <LinkReady t={t} link={start.data} />}
          {start.isError && (
            <div className="notice error" role="alert" data-testid="bank-connect-error">
              {errorText(start.error)}
            </div>
          )}
        </>
      )}
    </Frame>
  )
}
