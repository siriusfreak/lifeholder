import './DriveSettingsCard.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { Link } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { ConnectionIssue } from '../syshealth/ConnectionIssue.tsx'
import { SourceHealthLink } from '../syshealth/SourceHealthLink.tsx'
import { ScanProfileSection } from './ScanProfileSection.tsx'
import {
  connectionName,
  type DriveImport,
  DriveImportStatus,
  DriveService,
  type DriveSettings,
  isConnected,
  skipReasonName,
} from './work.ts'
import { workMessages } from './workI18n.ts'
import { ConnectionChip, LoadState, VisibilitySeg, type WorkT } from './workParts.tsx'

const RECENT = 5

// Settings.dc.html: the Drive folder and the household default "Новые документы и сканы:
// Личные | Общие" for the scans the watcher imports.
export function DriveSettingsCard() {
  const t = useT(workMessages)
  const id = useId()
  const settings = useQuery(
    DriveService.method.getDriveSettings,
    {},
    {
      select: (r) => r.settings,
    },
  )
  return (
    <section className="card" aria-labelledby={`${id}-title`} data-testid="drive-settings">
      <h2 id={`${id}-title`}>
        {t('drive.title')}
        {settings.data && (
          <ConnectionChip t={t} connection={connectionName(settings.data.connection)} />
        )}
      </h2>
      <p className="muted small dsc-intro">{t('drive.intro')}</p>
      <LoadState t={t} query={settings} testId="drive-settings">
        {(data) =>
          data && (
            <>
              {!isConnected(data.connection) && (
                <div className="notice" data-testid="drive-conn-hint">
                  {t('conn.hint')}
                </div>
              )}
              {/* Remount the form when the server's values change (another tab, SSE). */}
              <DriveForm
                key={`${data.folderName}|${data.defaultVisibility}|${data.enabled}`}
                t={t}
                initial={data}
              />
              <DriveStatus t={t} settings={data} />
              <ScanProfileSection />
            </>
          )
        }
      </LoadState>
    </section>
  )
}

function DriveForm({ t, initial }: { t: WorkT; initial: DriveSettings }) {
  const queryClient = useQueryClient()
  const errorText = useDescribeError(workMessages)
  const [folder, setFolder] = useState(initial.folderName)
  const [visibility, setVisibility] = useState(initial.defaultVisibility)
  const [enabled, setEnabled] = useState(initial.configured ? initial.enabled : true)
  const save = useMutation(DriveService.method.saveDriveSettings, {
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: svcKey(DriveService) }),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ folderName: folder, defaultVisibility: visibility, enabled })
  }
  return (
    <form className="form-grid" onSubmit={submit} data-testid="drive-form">
      <label className="stack">
        <span>{t('drive.folder')}</span>
        <input
          className="fld"
          required
          maxLength={200}
          value={folder}
          data-testid="drive-folder"
          onChange={(e) => setFolder(e.target.value)}
        />
      </label>
      <div className="stack">
        <span>{t('drive.visibility')}</span>
        <VisibilitySeg
          t={t}
          value={visibility}
          onChange={setVisibility}
          testId="drive-visibility"
          label={t('drive.visibility')}
        />
      </div>
      <label className="field">
        <input
          type="checkbox"
          checked={enabled}
          data-testid="drive-enabled"
          onChange={(e) => setEnabled(e.target.checked)}
        />
        {t('form.on')}
      </label>
      <div className="form-actions dsc-actions">
        <button
          type="submit"
          className="btn pri"
          disabled={save.isPending}
          data-testid="drive-save"
        >
          {t('form.save')}
        </button>
        {save.isSuccess && <span className="chip teal">{t('form.saved')}</span>}
        {save.isError && (
          <span className="notice error" role="alert" data-testid="drive-save-error">
            {errorText(save.error)}
          </span>
        )}
      </div>
    </form>
  )
}

function DriveStatus({ t, settings }: { t: WorkT; settings: DriveSettings }) {
  const errorText = useDescribeError(workMessages)
  const imports = useQuery(
    DriveService.method.listDriveImports,
    { limit: RECENT },
    { enabled: settings.configured, select: (r) => r.items },
  )
  const sync = useMutation(DriveService.method.syncDrive)
  if (!settings.configured) return null
  return (
    <>
      <div className="row" data-testid="drive-status">
        <span className="grow small">
          {t('drive.imported', { n: settings.importedCount })}
          <ConnectionIssue
            error={settings.lastError}
            synced={!!settings.lastSyncAt}
            testId="drive-issue"
          />
          <SourceHealthLink source="drive" />
        </span>
        <button
          type="button"
          className="btn"
          disabled={!settings.enabled || !isConnected(settings.connection) || sync.isPending}
          data-testid="drive-sync"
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
      <h3 className="small dsc-recent-title">{t('drive.recent')}</h3>
      {imports.data && imports.data.length === 0 && (
        <p className="muted small" data-testid="drive-imports-empty">
          {t('drive.none')}
        </p>
      )}
      {imports.data && imports.data.length > 0 && (
        <ul className="uploads" data-testid="drive-imports">
          {imports.data.map((f) => (
            <ImportRow key={f.id} t={t} file={f} />
          ))}
        </ul>
      )}
    </>
  )
}

function ImportRow({ t, file }: { t: WorkT; file: DriveImport }) {
  const { fmt } = useLocale()
  const skip = skipReasonName(file.skipReason)
  return (
    <li className="row" data-testid="drive-import">
      <span className="grow small">
        {file.name}
        <span className="muted xsmall dsc-hint">
          {file.importedAt ? fmt.dateTime(timestampDate(file.importedAt)) : ''}
        </span>
      </span>
      {file.status === DriveImportStatus.SKIPPED && skip ? (
        <span className="chip gray">{t(`drive.skipped.${skip}`)}</span>
      ) : file.documentId ? (
        <Link className="btn" to={links.document(file.documentId)}>
          {t('drive.open')}
        </Link>
      ) : null}
    </li>
  )
}
