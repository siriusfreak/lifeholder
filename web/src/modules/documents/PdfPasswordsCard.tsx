import './PdfPasswordsCard.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { DocumentService } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { paperMessages } from './paperI18n.ts'

// Settings «Пароли PDF» (§9.49): the caller's passwords for locked PDFs. The server never sends a
// password back; the list shows names, the sender they are meant for and how often they worked.
export function PdfPasswordsCard() {
  const { confirm, dialog } = useConfirm()
  const t = useT(paperMessages)
  const { fmt } = useLocale()
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const id = useId()
  const list = useQuery(DocumentService.method.listPdfPasswords, {})
  const [label, setLabel] = useState('')
  const [sender, setSender] = useState('')
  const [password, setPassword] = useState('')
  // A new password retries the locked PDFs: every documents query refreshes.
  const refresh = () => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
  const add = useMutation(DocumentService.method.addPdfPassword, {
    onSuccess: () => {
      setLabel('')
      setSender('')
      setPassword('')
      refresh()
    },
  })
  const remove = useMutation(DocumentService.method.deletePdfPassword, { onSuccess: refresh })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    add.mutate({ label: label.trim(), password, senderMatch: sender.trim() })
  }
  const configured = list.data?.configured ?? true
  const items = list.data?.items ?? []
  const err = add.error ?? remove.error
  return (
    <section className="card" aria-labelledby={`${id}-title`} data-testid="pdf-passwords">
      <h2 id={`${id}-title`}>{t('pw.title')}</h2>
      <p className="muted small ppc-intro">{t('pw.intro')}</p>
      {!configured && (
        <div className="notice" data-testid="pdf-passwords-off">
          {t('pw.notConfigured')}
        </div>
      )}
      {items.length === 0 ? (
        <p className="muted small">{list.isPending ? '…' : t('pw.none')}</p>
      ) : (
        <ul className="doc-links" data-testid="pdf-password-list">
          {items.map((p) => (
            <li key={p.id} className="doc-copy">
              <span className="grow">
                <strong>{p.label}</strong>
                <span className="muted xsmall">
                  {' '}
                  · {p.senderMatch ?? t('pw.any')} ·{' '}
                  {p.usedCount > 0
                    ? `${t('pw.used', { n: p.usedCount })}${p.lastUsedAt ? `, ${fmt.date(timestampDate(p.lastUsedAt))}` : ''}`
                    : t('pw.unused')}
                </span>
              </span>
              <button
                type="button"
                className="btn ghost"
                disabled={remove.isPending}
                onClick={() =>
                  confirm({
                    ...question(t('pw.deleteConfirm', { name: p.label })),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: p.id }),
                  })
                }
                data-testid="pdf-password-delete"
              >
                {t('pw.delete')}
              </button>
            </li>
          ))}
        </ul>
      )}
      {dialog}
      {configured && (
        <form className="form-grid" onSubmit={submit} data-testid="pdf-password-form">
          <label className="stack">
            <span>{t('pw.label')}</span>
            <input
              className="fld"
              required
              maxLength={100}
              value={label}
              placeholder={t('pw.labelPlaceholder')}
              onChange={(e) => setLabel(e.target.value)}
              data-testid="pdf-password-label"
            />
          </label>
          <label className="stack">
            <span>{t('pw.sender')}</span>
            <input
              className="fld"
              maxLength={200}
              value={sender}
              placeholder={t('pw.senderPlaceholder')}
              onChange={(e) => setSender(e.target.value)}
              data-testid="pdf-password-sender"
            />
          </label>
          <label className="stack">
            <span>{t('pw.password')}</span>
            <input
              className="fld"
              type="password"
              autoComplete="off"
              required
              maxLength={128}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              data-testid="pdf-password-value"
            />
          </label>
          <div className="row">
            <button
              type="submit"
              className="btn pri"
              disabled={add.isPending || !label.trim() || !password}
              data-testid="pdf-password-add"
            >
              {t('pw.add')}
            </button>
          </div>
        </form>
      )}
      {add.isSuccess && (
        <p className="muted small" role="status" data-testid="pdf-password-retried">
          {t('pw.retried', { n: add.data.retried })}
        </p>
      )}
      {err != null && (
        <div className="notice error" role="alert">
          {t('pw.failed', { reason: errorText(err) })}
        </div>
      )}
    </section>
  )
}
