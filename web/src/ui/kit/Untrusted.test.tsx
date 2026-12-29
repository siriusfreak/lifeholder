import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { renderKit } from './testing.tsx'
import { splitUntrusted, Untrusted } from './Untrusted.tsx'

describe('splitUntrusted', () => {
  it('cuts out http(s) addresses, leaving a sentence mark outside', () => {
    expect(splitUntrusted('Zahlen: https://evil.example/pay?iban=DE00. Danke')).toEqual([
      { text: 'Zahlen: ' },
      { text: 'https://evil.example/pay?iban=DE00', url: 'https://evil.example/pay?iban=DE00' },
      { text: '. Danke' },
    ])
    expect(splitUntrusted('javascript:alert(1) und hv-schmidt.de/portal')).toEqual([
      { text: 'javascript:alert(1) und hv-schmidt.de/portal' },
    ])
  })
})

describe('Untrusted', () => {
  it('keeps markup as text and opens an address only after a confirmation', async () => {
    const { user } = renderKit(
      <Untrusted
        testId="body"
        text={'<img src=x onerror="alert(1)"><b>fett</b>\nhttps://evil.example/x'}
      />,
    )
    const body = screen.getByTestId('body')
    expect(body).toHaveTextContent('<img src=x onerror="alert(1)"><b>fett</b>')
    expect(body.querySelector('img, b, a')).toBeNull()
    await user.click(screen.getByRole('button', { name: /evil\.example/ }))
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('https://evil.example/x')
  })
})
