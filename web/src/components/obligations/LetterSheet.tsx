import { useState } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import s from './LetterSheet.module.css'

export const messages = defineMessages({
  en: { title: 'Letter', copy: 'Copy', copied: 'Copied', print: 'Print', body: 'Letter text' },
  lazy: import.meta.glob('./LetterSheet.[a-z][a-z].ts', { import: 'default' }),
})

export interface Letter {
  subject: string
  body: string
  explanation: string
}

// A letter the app wrote for the person to send (a reply to the landlord, an objection): why it
// says what it says, the text to copy or print. Nothing is sent from here.
export function LetterSheet({
  letter,
  onClose,
  testId,
}: {
  letter: Letter | null
  onClose: () => void
  testId?: string
}) {
  const t = useT(messages)
  const [copied, setCopied] = useState(false)
  const canCopy = typeof navigator !== 'undefined' && !!navigator.clipboard
  return (
    <FormDrawer
      open={letter !== null}
      onClose={() => {
        setCopied(false)
        onClose()
      }}
      kind={t('title')}
      icon="mail"
      title={letter?.subject || t('title')}
      submitLabel={copied ? t('copied') : t('copy')}
      submitting={!canCopy}
      onSubmit={() => {
        if (letter && canCopy)
          void navigator.clipboard.writeText(letter.body).then(() => setCopied(true))
      }}
      footerStart={
        <Button
          variant="ghost"
          onPress={() => {
            const w = window.open('', '_blank')
            if (!w || !letter) return
            const pre = w.document.createElement('pre')
            pre.style.whiteSpace = 'pre-wrap'
            pre.style.font = '12pt serif'
            pre.textContent = letter.body
            w.document.body.appendChild(pre)
            w.print()
          }}
        >
          {t('print')}
        </Button>
      }
      width={560}
      {...(testId ? { testId } : {})}
    >
      {letter?.explanation && <p className={s.why}>{letter.explanation}</p>}
      <TextField label={t('body')} multiline rows={16} isReadOnly value={letter?.body ?? ''} />
    </FormDrawer>
  )
}
