import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  DocumentService,
  DuplexOrder,
  type ScanProfile,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { duplexMessages } from './duplexI18n.ts'

// The scanner profile of the duplex pairing (§9.69) in the Drive settings card («Система →
// Настройки», on REST until stage 8). The pairs themselves are on the document's page
// (DuplexEditor.tsx) and in «Входящие → Не распознано».

type DT = TFunction<MessageKey<typeof duplexMessages>>

// ScanProfileSection is the scanner profile in the Drive settings.
export function ScanProfileSection() {
  const t = useT(duplexMessages)
  const q = useQuery(DocumentService.method.getScanProfile, {})
  const p = q.data?.profile
  if (!p) return null
  return (
    <ScanProfileForm
      key={`${p.filenamePattern}|${p.windowS}|${p.orderPrior}|${p.enabled}|${p.autoMerge}`}
      t={t}
      initial={p}
    />
  )
}

function ScanProfileForm({ t, initial }: { t: DT; initial: ScanProfile }) {
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const id = useId()
  const [enabled, setEnabled] = useState(initial.enabled)
  const [pattern, setPattern] = useState(initial.filenamePattern)
  const [layout, setLayout] = useState(initial.tsLayout)
  const [windowS, setWindowS] = useState(String(initial.windowS))
  const [prior, setPrior] = useState<DuplexOrder>(initial.orderPrior || DuplexOrder.REVERSED)
  const save = useMutation(DocumentService.method.putScanProfile, {
    onSuccess: () => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) }),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({
      enabled,
      sources: initial.sources,
      filenamePattern: pattern,
      tsLayout: layout,
      windowS: Number(windowS),
      createdWindowS: initial.createdWindowS,
      orderPrior: prior,
      // Auto-merge is not built yet: the switch is shown off and never stored on.
      autoMerge: false,
    })
  }
  return (
    <form className="dx-profile" onSubmit={submit} data-testid="scan-profile">
      <h3 className="doc-h3">{t('profile.title')}</h3>
      <p className="muted small">{t('profile.intro')}</p>
      <label className="dx-check">
        <input
          type="checkbox"
          checked={enabled}
          onChange={(e) => setEnabled(e.target.checked)}
          data-testid="scan-profile-enabled"
        />
        <span>{t('profile.enabled')}</span>
      </label>
      <div className="form-grid dx-fields">
        <div className="stack">
          <label htmlFor={`${id}-pattern`}>{t('profile.pattern')}</label>
          <input
            id={`${id}-pattern`}
            className="fld"
            required
            maxLength={200}
            value={pattern}
            onChange={(e) => setPattern(e.target.value)}
            data-testid="scan-profile-pattern"
          />
        </div>
        <div className="stack">
          <label htmlFor={`${id}-layout`}>{t('profile.layout')}</label>
          <input
            id={`${id}-layout`}
            className="fld"
            required
            maxLength={40}
            value={layout}
            aria-describedby={`${id}-layout-hint`}
            onChange={(e) => setLayout(e.target.value)}
            data-testid="scan-profile-layout"
          />
          <span id={`${id}-layout-hint`} className="muted xsmall dx-hint">
            {t('profile.layoutHint')}
          </span>
        </div>
        <div className="stack">
          <label htmlFor={`${id}-window`}>{t('profile.window')}</label>
          <input
            id={`${id}-window`}
            className="fld"
            type="number"
            min={10}
            max={86400}
            required
            value={windowS}
            onChange={(e) => setWindowS(e.target.value)}
            data-testid="scan-profile-window"
          />
        </div>
        <div className="stack">
          <label htmlFor={`${id}-prior`}>{t('profile.prior')}</label>
          <select
            id={`${id}-prior`}
            className="fld"
            value={prior === DuplexOrder.SAME ? 'same' : 'reversed'}
            onChange={(e) =>
              setPrior(e.target.value === 'same' ? DuplexOrder.SAME : DuplexOrder.REVERSED)
            }
            data-testid="scan-profile-prior"
          >
            <option value="reversed">{t('order.reversed')}</option>
            <option value="same">{t('order.same')}</option>
          </select>
        </div>
      </div>
      <div className="dx-check-field">
        <label className="dx-check">
          <input
            type="checkbox"
            checked={false}
            disabled
            readOnly
            aria-describedby={`${id}-auto-hint`}
            data-testid="scan-profile-auto"
          />
          <span>{t('profile.auto')}</span>
        </label>
        <p
          id={`${id}-auto-hint`}
          className="muted xsmall dx-hint"
          data-testid="scan-profile-auto-hint"
        >
          {t('profile.autoSoon')}
        </p>
      </div>
      <p className="muted xsmall">
        {t('profile.stats', { accepted: initial.accepted, flipped: initial.flipped })}
      </p>
      <div className="row pg-row">
        <button
          type="submit"
          className="btn"
          disabled={save.isPending}
          data-testid="scan-profile-save"
        >
          {t('profile.save')}
        </button>
        {save.isSuccess && (
          <span className="muted small" role="status">
            {t('profile.saved')}
          </span>
        )}
      </div>
      {save.error != null && (
        <div className="notice error" role="alert">
          {t('profile.failed', { reason: errorText(save.error) })}
        </div>
      )}
    </form>
  )
}
