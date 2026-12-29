import { type FormEvent, type KeyboardEvent, useId } from 'react'
import { type TFunction, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { messages } from '../i18n.ts'

type T = TFunction<MessageKey<typeof messages>>

// A model id as people write it: «claude-sonnet-5-5» → «Claude Sonnet 5.5»; ids of another
// shape stay as they are.
export function modelLabel(id: string): string {
  const m = /^claude-(opus|sonnet|haiku)-(\d+)(?:-(\d+))?(?:-\d{8})?$/.exec(id)
  if (!m) return id
  const family = (m[1] ?? '').charAt(0).toUpperCase() + (m[1] ?? '').slice(1)
  return `Claude ${family} ${m[2]}${m[3] ? `.${m[3]}` : ''}`
}

// The message box: Enter sends, Shift+Enter breaks the line, the stop button aborts a running
// answer. The text is the caller's (a draft from «Спросить агента» lands in it unsent).
export function Composer({
  text,
  onText,
  available,
  webSearch,
  model,
  running,
  onSend,
  onStop,
  compact,
}: {
  text: string
  onText: (text: string) => void
  available: boolean
  webSearch: boolean
  model: string | undefined
  running: boolean
  onSend: (content: string) => void
  onStop: () => void
  compact?: boolean
}) {
  const t: T = useT(messages)
  const id = useId()
  function submit(e?: FormEvent) {
    e?.preventDefault()
    const c = text.trim()
    if (!c || running || !available) return
    onText('')
    onSend(c)
  }
  function onKey(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) submit(e)
  }
  return (
    <form className="composer" onSubmit={submit} data-testid="chat-composer">
      <label htmlFor={id} className="muted composer-label">
        {t('composer.label')}
      </label>
      {!available && (
        <p className="notice small" role="status" data-testid="chat-unavailable">
          {t('composer.unavailable')}
        </p>
      )}
      <textarea
        id={id}
        value={text}
        maxLength={8000}
        placeholder={compact ? t('panel.placeholder') : t('composer.placeholder')}
        title={t('composer.hint')}
        onChange={(e) => onText(e.target.value)}
        onKeyDown={onKey}
        disabled={!available}
        data-testid="chat-input"
      />
      <div className="composer-bar">
        {!compact && (
          <span className="chip">{webSearch ? t('composer.webAsk') : t('composer.webOff')}</span>
        )}
        {model && !compact && (
          <span className="chip" title={t('composer.model', { model })}>
            {modelLabel(model)}
          </span>
        )}
        {running ? (
          <button type="button" className="btn pri" onClick={onStop} data-testid="chat-stop">
            {t('composer.stop')}
          </button>
        ) : (
          <button
            type="submit"
            className="btn pri"
            disabled={!available || text.trim() === ''}
            data-testid="chat-send"
          >
            {t('composer.send')}
          </button>
        )}
      </div>
    </form>
  )
}
