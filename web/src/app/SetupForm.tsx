import { createClient } from '@connectrpc/connect'
import { useMutation, useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useRef, useState } from 'react'
import {
  type CompleteSetupResponse,
  IdentityService,
  type Setup,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { useDescribeError } from '../i18n/errors.ts'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { defineMessages } from '../i18n/messages.ts'
import { Button } from '../ui/kit/Button.tsx'
import { Card } from '../ui/kit/Card.tsx'
import { TextField } from '../ui/kit/TextField.tsx'
import s from './Setup.module.css'

// The first-run setup form (ADR 0004 §4, ADR 0008 §8): the owner of a fresh installation chooses one of the
// compiled country packs or no country pack, once. Packs are enabled only at startup, so when the choice
// changes which packs run, the server restarts itself (or asks the operator to), and the form waits until the
// new process answers with the chosen packs, then reloads the app.

export const setupMessages = defineMessages({
  en: {
    'setup.title': 'Set up lifeholder',
    'setup.intro':
      'Choose the country your household lives in. A country pack brings that country’s taxes, deadlines, public holidays, letters and forms. The choice is made once; afterwards the server restarts with it.',
    'setup.packs': 'Country',
    'setup.pack': '{country} ({id})',
    'setup.packHint': '{timezone}, {currency}',
    'setup.running': 'running now',
    'setup.none': 'No country pack',
    'setup.noneHint':
      'Records, budgets and documents without any country’s rules. Taxes and legal deadlines are not computed.',
    'setup.country': 'Country code (ISO 3166-1, for example FR)',
    'setup.timezone': 'Time zone (IANA, for example Europe/Paris)',
    'setup.currency': 'Currency (ISO 4217)',
    'setup.submit': 'Continue',
    'setup.restarting': 'The server is restarting with your choice. This page reloads by itself.',
    'setup.slow': 'The restart takes longer than expected. Reload the page in a moment.',
    'setup.manual':
      'Saved. The server applies the choice at its next start: ask the person who runs it to restart it, then reload this page.',
    'setup.reload': 'Reload',
    'setup.failed': 'That did not work: {reason}',
  },
  lazy: import.meta.glob('./SetupForm.[a-z][a-z].ts', { import: 'default' }),
})

const NONE = ''
// How often and how long the form asks whether the new process runs.
const POLL_MS = 2000
const POLL_LIMIT_MS = 120_000
// The old process may already answer with the chosen packs (no country pack for a country no running pack
// serves): the form believes such an answer only after the server was down once, or after this long.
const SETTLE_MS = 20_000

function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone ?? ''
  } catch {
    return ''
  }
}

function sameSet(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((x) => b.includes(x))
}

export interface SetupFormProps {
  setup: Setup
  // Reloads the app once the new process runs (window.location.reload; tests pass their own).
  reload?: () => void
  // How often the form asks whether the new process runs.
  pollMs?: number
}

export default function SetupForm({
  setup,
  reload = () => window.location.reload(),
  pollMs = POLL_MS,
}: SetupFormProps) {
  const t = useT(setupMessages)
  const { locale } = useLocale()
  const errorText = useDescribeError(setupMessages)
  const qc = useQueryClient()
  const id = useId()
  const first = setup.packs[0]?.id ?? NONE
  const [pack, setPack] = useState(
    setup.packs.some((p) => setup.enabledPacks.includes(p.id))
      ? (setup.enabledPacks[0] ?? first)
      : first,
  )
  const [country, setCountry] = useState('')
  const [timezone, setTimezone] = useState(browserZone)
  const [currency, setCurrency] = useState(setup.currency || 'EUR')
  // The packs the chosen setup runs with, fixed when it is sent.
  const [chosen, setChosen] = useState<string[]>([])
  const complete = useMutation(IdentityService.method.completeSetup, {
    onSuccess: (res) => {
      if (!res.restartNeeded) void qc.invalidateQueries()
    },
  })
  const regionName = (code: string) => {
    try {
      return new Intl.DisplayNames([locale], { type: 'region' }).of(code) ?? code
    } catch {
      return code
    }
  }
  if (complete.data?.restartNeeded) {
    return <SetupWaiting result={complete.data} chosen={chosen} reload={reload} pollMs={pollMs} />
  }
  return (
    <main className={s.page} data-testid="setup-form">
      <Card title={t('setup.title')} level={2}>
        <form
          className={s.stack}
          onSubmit={(e) => {
            e.preventDefault()
            setChosen(pack === NONE ? [] : [pack])
            complete.mutate(
              pack === NONE
                ? {
                    pack: NONE,
                    country: country.trim().toUpperCase(),
                    timezone: timezone.trim(),
                    currency: currency.trim().toUpperCase(),
                  }
                : { pack },
            )
          }}
        >
          <p className={s.note}>{t('setup.intro')}</p>
          <fieldset className={s.choices}>
            <legend>{t('setup.packs')}</legend>
            {setup.packs.map((p) => (
              <label key={p.id} className={s.choice}>
                <input
                  type="radio"
                  name={`${id}-pack`}
                  value={p.id}
                  checked={pack === p.id}
                  onChange={() => setPack(p.id)}
                  data-testid={`setup-pack-${p.id}`}
                />
                <span>
                  {t('setup.pack', { country: regionName(p.country), id: p.id })}
                  {setup.enabledPacks.includes(p.id) && (
                    <span className={s.hint}> · {t('setup.running')}</span>
                  )}
                  <span className={s.hint}>
                    {t('setup.packHint', { timezone: p.timezone, currency: p.currency })}
                  </span>
                </span>
              </label>
            ))}
            <label className={s.choice}>
              <input
                type="radio"
                name={`${id}-pack`}
                value={NONE}
                checked={pack === NONE}
                onChange={() => setPack(NONE)}
                data-testid="setup-pack-none"
              />
              <span>
                {t('setup.none')}
                <span className={s.hint}>{t('setup.noneHint')}</span>
              </span>
            </label>
          </fieldset>
          {pack === NONE && (
            <div className={s.stack}>
              <TextField
                label={t('setup.country')}
                value={country}
                onChange={setCountry}
                maxLength={2}
                isRequired
                data-testid="setup-country"
              />
              <TextField
                label={t('setup.timezone')}
                value={timezone}
                onChange={setTimezone}
                maxLength={64}
                isRequired
                data-testid="setup-timezone"
              />
              <TextField
                label={t('setup.currency')}
                value={currency}
                onChange={setCurrency}
                maxLength={3}
                data-testid="setup-currency"
              />
            </div>
          )}
          {complete.error && (
            <p className={s.note} role="alert">
              {t('setup.failed', { reason: errorText(complete.error) })}
            </p>
          )}
          <div>
            <Button
              type="submit"
              variant="pri"
              isDisabled={complete.isPending}
              data-testid="setup-submit"
            >
              {t('setup.submit')}
            </Button>
          </div>
        </form>
      </Card>
    </main>
  )
}

// After a choice that needs a restart: waits until the server answers with the chosen packs (the new
// process; the old one still answers while it drains), then reloads the app, which reads the new modules.
function SetupWaiting({
  result,
  chosen,
  reload,
  pollMs,
}: {
  result: CompleteSetupResponse
  chosen: string[]
  reload: () => void
  pollMs: number
}) {
  const t = useT(setupMessages)
  const transport = useTransport()
  const [slow, setSlow] = useState(false)
  const reloadRef = useRef(reload)
  reloadRef.current = reload
  useEffect(() => {
    if (!result.restarting) return
    const client = createClient(IdentityService, transport)
    const started = Date.now()
    let gone = false
    let down = false
    const tick = async () => {
      try {
        const res = await client.getMe({})
        if (
          !gone &&
          sameSet(res.me?.packs ?? [], chosen) &&
          (down || Date.now() - started > SETTLE_MS)
        ) {
          reloadRef.current()
          return
        }
      } catch {
        // The old process is gone and the new one not up yet.
        down = true
      }
      if (gone) return
      if (Date.now() - started > POLL_LIMIT_MS) setSlow(true)
      else timer = window.setTimeout(tick, pollMs)
    }
    let timer = window.setTimeout(tick, pollMs)
    return () => {
      gone = true
      window.clearTimeout(timer)
    }
  }, [result.restarting, transport, chosen, pollMs])
  return (
    <main className={s.page} data-testid="setup-waiting">
      <Card title={t('setup.title')} level={2}>
        <div className={s.stack}>
          <p role="status">
            {result.restarting ? t(slow ? 'setup.slow' : 'setup.restarting') : t('setup.manual')}
          </p>
          {(!result.restarting || slow) && (
            <div>
              <Button onPress={reload} data-testid="setup-reload">
                {t('setup.reload')}
              </Button>
            </div>
          )}
        </div>
      </Card>
    </main>
  )
}
