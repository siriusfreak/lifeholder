import { Focusable } from 'react-aria-components'
import { Tooltip } from './Tooltip.tsx'
import './Term.css'

export interface TermProps {
  // The term as the country pack writes it ("Anlage N", "Freistellungsauftrag").
  children: string
  // The pack's legal language (Manifest.LegalTerms, "de"): the term keeps it in every interface
  // language, so screen readers and hyphenation read it as that language.
  lang: string
  // The pack glossary's explanation in the reader's language; without one the term is shown alone.
  explanation?: string
}

// Term is a legal term of the household's country pack (ADR 0009 §1): it stays in the pack's
// legal language in every interface language, and the glossary explains it in the reader's as a
// tooltip, on hover and at once on keyboard focus (the term is a tab stop only when it has one).
// The explanation is never the only copy of what a page says.
export function Term({ children, lang, explanation }: TermProps) {
  if (!explanation) {
    return (
      <span className="kit-term" lang={lang}>
        {children}
      </span>
    )
  }
  return (
    <Tooltip content={explanation}>
      <Focusable>
        {/* biome-ignore lint/a11y/noNoninteractiveTabindex: the tooltip's trigger is reached by keyboard too (Tooltip). */}
        <span className="kit-term kit-term-explained" lang={lang} tabIndex={0}>
          {children}
        </span>
      </Focusable>
    </Tooltip>
  )
}
