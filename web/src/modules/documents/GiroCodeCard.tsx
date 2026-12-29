import { useState } from 'react'
import type { Document } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { paperMessages } from './paperI18n.ts'

// The GiroCode (EPC QR) printed on an invoice (§9.51): payee, IBAN, amount and Verwendungszweck as
// the code states them, each with a copy button for the banking app.
export function GiroCodeCard({ doc }: { doc: Document }) {
  const t = useT(paperMessages)
  const { fmt } = useLocale()
  const epc = doc.epc
  if (!epc) return null
  const iban = epc.iban.replace(/(.{4})/g, '$1 ').trim()
  const reference = epc.reference ?? epc.text ?? ''
  const amount = epc.amount?.amount
  const rows: {
    key: 'epc.name' | 'epc.iban' | 'epc.bic' | 'epc.amount' | 'epc.reference' | 'epc.info'
    shown: string
    copy: string
  }[] = [
    { key: 'epc.name', shown: epc.name, copy: epc.name },
    { key: 'epc.iban', shown: iban, copy: epc.iban },
  ]
  if (epc.bic) rows.push({ key: 'epc.bic', shown: epc.bic, copy: epc.bic })
  if (amount)
    rows.push({
      key: 'epc.amount',
      shown: fmt.money(amount, epc.amount?.currency || 'EUR'),
      copy: amount,
    })
  if (reference) rows.push({ key: 'epc.reference', shown: reference, copy: reference })
  if (epc.info) rows.push({ key: 'epc.info', shown: epc.info, copy: epc.info })
  return (
    <section className="card" data-testid="document-epc">
      <h3 className="doc-h3">{t('epc.title')}</h3>
      <p className="muted xsmall">{t('epc.hint')}</p>
      <dl className="doc-kv">
        {rows.map((r) => (
          <div className="kv epc-row" key={r.key}>
            <dt>{t(r.key)}</dt>
            <dd>
              <span className="epc-val" data-testid={`epc-${r.key.slice(4)}`}>
                {r.shown}
              </span>
              <CopyButton text={r.copy} label={t('epc.copyLabel', { what: t(r.key) })} />
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const t = useT(paperMessages)
  const [copied, setCopied] = useState(false)
  if (typeof navigator === 'undefined' || !navigator.clipboard) return null
  return (
    <button
      type="button"
      className="btn ghost epc-copy"
      aria-label={label}
      title={label}
      onClick={() => {
        void navigator.clipboard.writeText(text).then(() => {
          setCopied(true)
          setTimeout(() => setCopied(false), 1500)
        })
      }}
    >
      {copied ? t('epc.copied') : t('epc.copy')}
    </button>
  )
}
