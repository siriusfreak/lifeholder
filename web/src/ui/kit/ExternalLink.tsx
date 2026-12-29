import type { ReactNode } from 'react'
import { Button as AriaButton } from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { useConfirm } from './Dialog.tsx'
import './ExternalLink.css'
import { kitMessages } from './messages.ts'

// externalHref is the http(s) URL of href, or null for anything else (javascript:, data:, a
// relative path).
export function externalHref(href: string): URL | null {
  try {
    const u = new URL(href)
    return u.protocol === 'http:' || u.protocol === 'https:' ? u : null
  } catch {
    return null
  }
}

export interface ExternalLinkProps {
  href: string
  children: ReactNode
  // Opens the URL after the person confirmed; window.open by default.
  open?: (url: string) => void
}

const openWindow = (url: string) => {
  window.open(url, '_blank', 'noopener,noreferrer')
}

// A link that leaves Lifeholder, written by an agent or taken from a record (AGENT-FIRST §1.5,
// ds.css .msg-link-ext): it shows its domain and opens only after the person confirmed the
// address, so a link an injected instruction made (https://evil/?q=<IBAN>) never sends anything
// with one click. A non-http(s) href renders its text only.
export function ExternalLink({ href, children, open = openWindow }: ExternalLinkProps) {
  const t = useT(kitMessages)
  const { confirm, dialog } = useConfirm()
  const url = externalHref(href)
  if (!url) return <>{children}</>
  const domain = url.hostname
  return (
    <>
      <AriaButton
        className="kit-external-link"
        // Its name is the visible text and the domain; it asks before it goes anywhere.
        aria-haspopup="dialog"
        onPress={async () => {
          const ok = await confirm({
            title: t('kit.ext.title'),
            message: (
              <>
                {t('kit.ext.message', { domain })}
                <code className="kit-external-link-url">{url.href}</code>
              </>
            ),
            confirmLabel: t('kit.ext.open'),
            tone: 'default',
            icon: <Icon name="ext" size={16} />,
          })
          if (ok) open(url.href)
        }}
      >
        {children} <small className="kit-external-link-domain">{domain}</small>{' '}
        <Icon name="ext" size={12} />
      </AriaButton>
      {dialog}
    </>
  )
}
