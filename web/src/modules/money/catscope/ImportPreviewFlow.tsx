import { useMutation, useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useT } from '../../../i18n/I18nProvider.tsx'
import type { ImportOutcome, Visibility } from '../financeApi.ts'
import { catKeys, type ImportPreview, useCatScopeApi } from './api.ts'
import { ImportPreviewPanel } from './ImportPreviewPanel.tsx'
import { catMessages } from './i18n.ts'

const TOGGLE_KEY = 'lh.money.importPreview'

// The «show what will be added first» switch, remembered per viewer (on unless switched off).
export function usePreviewToggle(): [boolean, (v: boolean) => void] {
  const [on, setOn] = useState(() => {
    try {
      return window.localStorage.getItem(TOGGLE_KEY) !== 'off'
    } catch {
      return true
    }
  })
  const set = (v: boolean) => {
    setOn(v)
    try {
      window.localStorage.setItem(TOGGLE_KEY, v ? 'on' : 'off')
    } catch {
      // private window: the choice lasts for this visit
    }
  }
  return [on, set]
}

export function PreviewToggle({ on, onChange }: { on: boolean; onChange: (v: boolean) => void }) {
  const t = useT(catMessages)
  return (
    <label className="field pv-toggle">
      <input
        type="checkbox"
        checked={on}
        data-testid="import-preview-toggle"
        onChange={(e) => onChange(e.target.checked)}
      />
      {t('pv.toggle')}
    </label>
  )
}

// One file through preview → commit (§9.66). onDone gets the import, or null when cancelled.
export function ImportPreviewFlow({
  file,
  accountId,
  visibility,
  onDone,
  onError,
}: {
  file: File
  accountId: string
  visibility: Visibility
  onDone: (outcome: ImportOutcome | null) => void
  onError: (err: unknown) => void
}) {
  const t = useT(catMessages)
  const api = useCatScopeApi()
  const [target, setTarget] = useState(accountId)
  const preview = useQuery<ImportPreview>({
    queryKey: catKeys.importPreview(file, target),
    queryFn: () => api.previewImport(file, target || undefined),
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
  })
  const commit = useMutation({
    mutationFn: (skipRows: number[]) =>
      api.commitImport(file, { accountId: target || undefined, visibility, skipRows }),
    onSuccess: (outcome) => onDone(outcome),
    onError,
  })
  // A file the preview refuses is reported like a failed import (unknown format, the spouse's
  // shared account, …), once.
  const reported = useRef(false)
  const failed = preview.isError ? preview.error : null
  useEffect(() => {
    if (failed && !reported.current) {
      reported.current = true
      onError(failed)
    }
  }, [failed, onError])
  if (failed) return null
  if (!preview.data) {
    return (
      <p className="muted xsmall" role="status" data-testid="import-preview-loading">
        {t('pv.loading', { file: file.name })}
      </p>
    )
  }
  return (
    <ImportPreviewPanel
      key={target}
      preview={preview.data}
      busy={commit.isPending || preview.isFetching}
      onCommit={(skip) => commit.mutate(skip)}
      onCancel={() => onDone(null)}
      onUseAccount={setTarget}
    />
  )
}
