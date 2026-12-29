import { type FormEvent, type ReactNode, useId, useState } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { Button } from './Button.tsx'
import { MoneyInput } from './MoneyInput.tsx'
import { kitMessages } from './messages.ts'
import { SegmentedControl } from './SegmentedControl.tsx'
import { TextField } from './TextField.tsx'
import './QuestionCard.css'

// A field of an agent's question: flat, like an MCP form elicitation (AGENT-FIRST §2.1). Never a
// password, an IBAN, a card number or a code: the schema cannot ask for those.
export type QuestionField =
  | {
      kind: 'choice'
      name: string
      label: string
      options: readonly { value: string; label: string }[]
    }
  | { kind: 'money'; name: string; label: string; optional?: boolean; currency?: string }
  | { kind: 'text'; name: string; label: string; optional?: boolean }

export interface QuestionCardProps {
  // The agent's own words: plain text, links are not rendered.
  question: string
  // Who asks («Claude · Ноутбук Анны»), as an ActorChip.
  author?: ReactNode
  // At the right of the head (expiry «ещё 5 дн.»).
  meta?: ReactNode
  // Up to three fields.
  fields: readonly QuestionField[]
  // Under the buttons («ответ вернётся в поручение “Поездки 2026”»).
  footnote?: string
  onAnswer: (values: Readonly<Record<string, string>>) => void
  onDontKnow?: () => void
  onSkip?: () => void
  isPending?: boolean
}

function initial(fields: readonly QuestionField[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const f of fields) out[f.name] = f.kind === 'choice' ? (f.options[0]?.value ?? '') : ''
  return out
}

// An agent's question in the queue or the chat (shell/shell-home.html «Вопрос агента»): the
// question, a short form, «Ответить · Не знаю · Пропустить». Labelled as the agent's: its text can
// come from what the agent read, so nothing in it is a link.
export function QuestionCard({
  question,
  author,
  meta,
  fields,
  footnote,
  onAnswer,
  onDontKnow,
  onSkip,
  isPending,
}: QuestionCardProps) {
  const t = useT(kitMessages)
  const id = useId()
  const [values, setValues] = useState(() => initial(fields))
  const set = (name: string, v: string) => setValues((x) => ({ ...x, [name]: v }))
  const missing = fields.some((f) => f.kind !== 'choice' && !f.optional && !values[f.name]?.trim())
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!missing && !isPending) onAnswer(values)
  }
  return (
    <section className="kit-question-card" aria-labelledby={`${id}-q`}>
      <div className="kit-question-card-head">
        <span className="kit-question-card-icon" aria-hidden="true">
          <Icon name="chat" size={14} />
        </span>
        <b className="kit-question-card-label">{t('kit.question.label')}</b>
        {author}
        {meta && <span className="kit-question-card-meta">{meta}</span>}
      </div>
      <p id={`${id}-q`} className="kit-question-card-text">
        {question}
      </p>
      <form className="kit-question-card-form" onSubmit={submit}>
        {fields
          .slice(0, 3)
          .map((f) =>
            f.kind === 'choice' ? (
              <SegmentedControl
                key={f.name}
                label={f.label}
                block
                options={f.options.map((o) => ({ value: o.value, label: o.label }))}
                value={values[f.name] ?? ''}
                onChange={(v) => set(f.name, v)}
              />
            ) : f.kind === 'money' ? (
              <MoneyInput
                key={f.name}
                label={f.label}
                optional={f.optional}
                value={values[f.name] ?? ''}
                onChange={(v) => set(f.name, v)}
                {...(f.currency ? { currency: f.currency } : {})}
              />
            ) : (
              <TextField
                key={f.name}
                label={f.label}
                optional={f.optional}
                value={values[f.name] ?? ''}
                onChange={(v) => set(f.name, v)}
              />
            ),
          )}
        <div className="kit-question-card-actions">
          <Button type="submit" variant="pri" isDisabled={missing || isPending === true}>
            {t('kit.question.answer')}
          </Button>
          {onDontKnow && (
            <Button variant="ghost" onPress={onDontKnow} isDisabled={isPending === true}>
              {t('kit.question.dontKnow')}
            </Button>
          )}
          {onSkip && (
            <Button variant="ghost" onPress={onSkip} isDisabled={isPending === true}>
              {t('kit.question.skip')}
            </Button>
          )}
          {footnote && <span className="kit-question-card-foot">{footnote}</span>}
        </div>
      </form>
    </section>
  )
}
