import { describe, expect, it } from 'vitest'
import { tidyMailText } from './mailText.ts'

describe('tidyMailText', () => {
  it('folds a tracker link with its brackets on lines of their own into one link', () => {
    const text =
      'Neu im Shop\r\n\r\nJetzt ansehen<\r\nhttps://c.gle/AbCdEf123_xyz\r\n>\r\n\r\n\r\n\r\nMuster GmbH\r\n<https://c.gle/Q9>\n'
    expect(tidyMailText(text)).toEqual([
      { text: 'Neu im Shop\n\nJetzt ansehen ' },
      { text: '', url: 'https://c.gle/AbCdEf123_xyz' },
      { text: '\n\nMuster GmbH\n' },
      { text: '', url: 'https://c.gle/Q9' },
    ])
  })

  it('reads «Text<<url>>» and Markdown links, and bare addresses without the full stop', () => {
    expect(
      tidyMailText(
        'Mehr<<https://muster.example/a?b=1>> [Abmelden](https://muster.example/u) Siehe https://muster.example/x.',
      ),
    ).toEqual([
      { text: 'Mehr ' },
      { text: '', url: 'https://muster.example/a?b=1' },
      { text: ' ' },
      { text: 'Abmelden', url: 'https://muster.example/u' },
      { text: ' Siehe ' },
      { text: '', url: 'https://muster.example/x' },
      { text: '.' },
    ])
  })

  it('keeps a chip apart from the words around it, not from punctuation', () => {
    expect(
      tidyMailText('Ihr Paket ist unterwegs<https://c.gle/a>Muster GmbH (https://c.gle/b), fertig'),
    ).toEqual([
      { text: 'Ihr Paket ist unterwegs ' },
      { text: '', url: 'https://c.gle/a' },
      { text: ' Muster GmbH (' },
      { text: '', url: 'https://c.gle/b' },
      { text: '), fertig' },
    ])
  })

  it('keeps markup as characters and leaves other schemes alone', () => {
    expect(tidyMailText('<b>Hallo Anna</b>\n<a href="javascript:alert(1)">x</a>')).toEqual([
      { text: '<b>Hallo Anna</b>\n<a href="javascript:alert(1)">x</a>' },
    ])
  })
})
