import './VersionsPanel.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import {
  type Document,
  DocumentService,
  VersionSource,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { KEEP_ORIGINAL_LAW, keepName } from './keepOriginal.ts'
import { versionMessages } from './versionsI18n.ts'

// VersionsPanel shows the document's version chain (newest first) and where the paper original is
// kept (§9.44); the owner links or unlinks a predecessor. The place itself is edited with the
// document's other fields («Изменить»).
export function VersionsPanel({ doc }: { doc: Document }) {
  const t = useT(versionMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const qc = useQueryClient()
  const location = useLocation()
  const ids = useId()
  const v = useQuery(DocumentService.method.getDocumentVersions, { id: doc.id })
  const [older, setOlder] = useState('')
  const link = useMutation(DocumentService.method.setDocumentSupersedes, {
    onSuccess: () => {
      setOlder('')
      void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
    },
  })
  const chain = v.data?.chain ?? []
  const keep = keepName(v.data?.keepOriginal)

  return (
    <section className="card" data-testid="document-versions">
      <h3 className="doc-h3">{t('ver.title')}</h3>
      {doc.supersededBy && (
        <div className="notice" data-testid="document-newer">
          <span className="dvp-banner-text">{t('ver.newer')}</span>
          <Link className="btn" to={links.document(doc.supersededBy)} state={location.state}>
            {t('ver.openNewer')}
          </Link>
        </div>
      )}
      {chain.length > 1 ? (
        <ol className="doc-links" data-testid="document-version-chain">
          {chain.map((x) => (
            <li key={x.id} className="doc-copy">
              <span className="grow">
                {x.id === doc.id ? (
                  <strong>{x.title}</strong>
                ) : (
                  <Link to={links.document(x.id)} state={location.state}>
                    {x.title}
                  </Link>
                )}
                <span className="muted xsmall">
                  {x.documentDate ? ` · ${fmt.date(x.documentDate)}` : ''}
                  {x.id === doc.id ? ` · ${t('ver.this')}` : ''}
                  {x.source !== undefined && x.source !== VersionSource.UNSPECIFIED
                    ? ` · ${t(x.source === VersionSource.AUTO ? 'ver.auto' : 'ver.manual')}`
                    : ''}
                </span>
              </span>
              {x.current && <span className="chip teal">{t('ver.current')}</span>}
            </li>
          ))}
        </ol>
      ) : (
        <p className="muted small">{v.isPending ? '…' : t('ver.none')}</p>
      )}
      {doc.isMine && (
        <div className="row dvp-actions">
          {(v.data?.candidates.length ?? 0) > 0 && (
            <>
              <select
                id={`${ids}-o`}
                className="fld"
                aria-label={t('ver.link')}
                value={older}
                onChange={(e) => setOlder(e.target.value)}
                data-testid="document-version-select"
              >
                <option value="">{t('ver.link')}</option>
                {v.data?.candidates.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.title}
                    {c.documentDate ? ` · ${fmt.date(c.documentDate)}` : ''}
                  </option>
                ))}
              </select>
              <button
                type="button"
                className="btn"
                disabled={!older || link.isPending}
                onClick={() => link.mutate({ id: doc.id, olderId: older })}
                data-testid="document-version-link"
              >
                {t('ver.linkSave')}
              </button>
            </>
          )}
          {doc.supersedesId && (
            <button
              type="button"
              className="btn ghost"
              disabled={link.isPending}
              onClick={() => link.mutate({ id: doc.id })}
              data-testid="document-version-unlink"
            >
              {t('ver.unlink')}
            </button>
          )}
        </div>
      )}

      <h3 className="doc-h3">{t('orig.title')}</h3>
      {keep && (
        <p className="xsmall" data-testid="document-keep-original">
          {t(`orig.keep.${keep}`)}{' '}
          <a href={KEEP_ORIGINAL_LAW[keep].url} target="_blank" rel="noreferrer noopener">
            {KEEP_ORIGINAL_LAW[keep].law}
          </a>
        </p>
      )}
      <p className="small" data-testid="document-original">
        {doc.originalLocation || <span className="muted">{t('orig.none')}</span>}
      </p>
      {link.error != null && (
        <div className="notice error" role="alert">
          {t('ver.failed', { reason: errorText(link.error) })}
        </div>
      )}
    </section>
  )
}
