import { useEffect, useState } from 'react'
import { defaultBaseUrl } from '../../api/client.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Card } from '../../ui/kit/Card.tsx'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import s from './syshealth.module.css'

// Settings → System «Units» (ADR 0001 §11): every unit the server was built with (core modules,
// country packs, plugins), what became of it at the start, the plugins' versions and where their
// code comes from, the units holding the system role, their egress hosts and the agent tools they
// add. The startup report, GET /api/units.

export interface UnitEntry {
  id: string
  kind: 'module' | 'pack' | 'plugin'
  status: UnitStatus
  requires?: string
  version: string
  module: string
  package?: string
  title?: string
  system_fanout?: string
  egress?: string[]
  tools?: string[]
  countries?: string[]
}

export type UnitStatus = 'enabled' | 'disabled' | 'dependency' | 'not_configured' | 'not_applicable'

export interface UnitReport {
  profile: string
  units: UnitEntry[]
}

const messages = defineMessages({
  ru: {
    title: 'Компоненты',
    profile: 'Сборка: {profile}',
    loading: 'Загрузка…',
    failed: 'Не удалось загрузить список компонентов.',
    modules: 'Модули ядра',
    packs: 'Страновые пакеты',
    plugins: 'Плагины',
    'kind.module': 'Модуль',
    'kind.pack': 'Пакет',
    'kind.plugin': 'Плагин',
    'status.enabled': 'Включён',
    'status.disabled': 'Отключён настройкой',
    'status.dependency': 'Отключён: нужен {requires}',
    'status.not_configured': 'Не настроен',
    'status.not_applicable': 'Не для этой страны',
    fanout: 'Системная роль: {reason}',
    egress: 'Сеть: {hosts}',
    tools: 'Инструменты агента: {tools}',
    source: 'Код: {module} {version}',
    noPlugins: 'Плагинов в сборке нет.',
  },
  en: {
    title: 'Units',
    profile: 'Build: {profile}',
    loading: 'Loading…',
    failed: 'The units could not be loaded.',
    modules: 'Core modules',
    packs: 'Country packs',
    plugins: 'Plugins',
    'kind.module': 'Module',
    'kind.pack': 'Pack',
    'kind.plugin': 'Plugin',
    'status.enabled': 'Enabled',
    'status.disabled': 'Disabled by configuration',
    'status.dependency': 'Disabled: needs {requires}',
    'status.not_configured': 'Not configured',
    'status.not_applicable': 'Not for this country',
    fanout: 'System role: {reason}',
    egress: 'Network: {hosts}',
    tools: 'Agent tools: {tools}',
    source: 'Code: {module} {version}',
    noPlugins: 'This build has no plugins.',
  },
})

const TONE: Record<UnitStatus, StatusTone> = {
  enabled: 'ok',
  disabled: 'neutral',
  dependency: 'warn',
  not_configured: 'warn',
  not_applicable: 'neutral',
}

// fetchUnits reads the startup report.
export async function fetchUnits(): Promise<UnitReport> {
  const res = await fetch(`${defaultBaseUrl()}/units`, { credentials: 'same-origin' })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return (await res.json()) as UnitReport
}

export function UnitsCard({ load = fetchUnits }: { load?: () => Promise<UnitReport> }) {
  const t = useT(messages)
  const [report, setReport] = useState<UnitReport | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let live = true
    load().then(
      (r) => live && setReport(r),
      () => live && setFailed(true),
    )
    return () => {
      live = false
    }
  }, [load])

  const status = (u: UnitEntry) => (
    <StatusChip tone={TONE[u.status]}>
      {t(`status.${u.status}`, { requires: u.requires ?? '' })}
    </StatusChip>
  )
  const body = () => {
    if (failed) return <p className={s.muted}>{t('failed')}</p>
    if (!report) return <p className={s.muted}>{t('loading')}</p>
    const of = (kind: UnitEntry['kind']) => report.units.filter((u) => u.kind === kind)
    const modules = of('module')
    const off = modules.filter((u) => u.status !== 'enabled')
    return (
      <>
        <p className={s.muted}>{t('profile', { profile: report.profile })}</p>
        <h3>{t('plugins')}</h3>
        {of('plugin').length === 0 ? (
          <p className={s.muted}>{t('noPlugins')}</p>
        ) : (
          <ul data-testid="units-plugins">
            {of('plugin').map((u) => (
              <li key={u.id} data-testid={`unit-${u.id}`}>
                <strong>{u.title || u.id}</strong> {u.version} {status(u)}
                <div className={s.muted}>
                  {t('source', { module: u.package || u.module, version: u.version })}
                </div>
                {u.system_fanout && (
                  <div className={s.muted}>{t('fanout', { reason: u.system_fanout })}</div>
                )}
                {u.egress && u.egress.length > 0 && (
                  <div className={s.muted}>{t('egress', { hosts: u.egress.join(', ') })}</div>
                )}
                {u.tools && u.tools.length > 0 && (
                  <div className={s.muted}>{t('tools', { tools: u.tools.join(', ') })}</div>
                )}
              </li>
            ))}
          </ul>
        )}
        <h3>{t('packs')}</h3>
        <ul data-testid="units-packs">
          {of('pack').map((u) => (
            <li key={u.id} data-testid={`unit-${u.id}`}>
              <strong>{u.id}</strong> {u.version} {status(u)}
            </li>
          ))}
        </ul>
        <h3>{t('modules')}</h3>
        <p className={s.muted} data-testid="units-modules">
          {modules
            .filter((u) => u.status === 'enabled')
            .map((u) => u.id)
            .join(', ')}
        </p>
        {off.length > 0 && (
          <ul data-testid="units-modules-off">
            {off.map((u) => (
              <li key={u.id} data-testid={`unit-${u.id}`}>
                <strong>{u.id}</strong> {status(u)}
              </li>
            ))}
          </ul>
        )}
      </>
    )
  }
  return (
    <div data-testid="syshealth-units">
      <Card title={t('title')}>{body()}</Card>
    </div>
  )
}
