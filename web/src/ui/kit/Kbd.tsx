import { Keyboard } from 'react-aria-components'
import './Kbd.css'

// A key or shortcut as the user types it («⌘K», «Esc», «G M»): ds.css .kbd. Several keys of a
// chord are separate caps. Shortcuts are a desktop hint: on a touch screen the caps are not shown
// ([data-touch], pointer: coarse).
export function Kbd({ keys, label }: { keys: string | readonly string[]; label?: string }) {
  const list = typeof keys === 'string' ? [keys] : keys
  return (
    <span className="kit-kbd" {...(label ? { 'aria-label': label } : {})}>
      {list.map((k) => (
        <Keyboard key={k} className="kit-kbd-key">
          {k}
        </Keyboard>
      ))}
    </span>
  )
}

// A row of «keys — what they do» under a list or a dialog (ds.css .hints).
export function KbdHints({
  items,
}: {
  items: readonly { keys: string | readonly string[]; text: string }[]
}) {
  return (
    <span className="kit-kbd-hints">
      {items.map((h) => (
        <span key={h.text} className="kit-kbd-hint">
          <Kbd keys={h.keys} />
          {h.text}
        </span>
      ))}
    </span>
  )
}
