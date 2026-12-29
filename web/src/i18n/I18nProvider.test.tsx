import { act, render, screen } from '@testing-library/react'
import { Suspense } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import { preload } from './dictionaries.ts'
import { decimalMark, intlLocale, localizeDecimal, pluralCategory, pluralForm } from './format.ts'
import { I18nProvider, useLocale, useT } from './I18nProvider.tsx'
import { defineMessages, type Locale, type Messages, translate } from './messages.ts'

// A dictionary whose Russian file loads when the test says so (at the latest after it: the
// dictionaries stay registered, and preload() waits for every one).
const gates: (() => void)[] = []
function lazyDictionary(en: Record<string, string>, ru: Record<string, string>) {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  gates.push(release)
  const messages = defineMessages({
    en,
    lazy: { './t.ru.ts': () => gate.then(() => ru) },
  })
  return { messages, release }
}

afterEach(() => {
  for (const release of gates.splice(0)) release()
  document.head.querySelector('link[rel="manifest"]')?.remove()
})

type Dict = Messages<'title'>

function Title({ messages }: { messages: Dict }) {
  const t = useT(messages)
  return <h1>{t('title')}</h1>
}

// A label read with translate(), as the shell reads a module's: it does not suspend.
function Label({ messages }: { messages: Dict }) {
  const { locale } = useLocale()
  return <span>{translate(messages, locale, 'title')}</span>
}

function SwitchTo({ locale }: { locale: Locale }) {
  const { setLocale } = useLocale()
  return (
    <button type="button" onClick={() => setLocale(locale)}>
      {locale}
    </button>
  )
}

describe('I18nProvider with per-locale dictionaries', () => {
  it('suspends a component until its locale has loaded', async () => {
    const { messages, release } = lazyDictionary({ title: 'Money' }, { title: 'Деньги' })
    render(
      <I18nProvider initialLocale="ru">
        <Suspense fallback={<p>loading</p>}>
          <Title messages={messages} />
        </Suspense>
      </I18nProvider>,
    )
    expect(screen.getByText('loading')).toBeInTheDocument()
    await act(async () => {
      release()
      await preload('ru')
    })
    expect(await screen.findByRole('heading', { name: 'Деньги' })).toBeInTheDocument()
  })

  it('renders English at once and never suspends in English', () => {
    const { messages } = lazyDictionary({ title: 'Money' }, { title: 'Деньги' })
    render(
      <I18nProvider initialLocale="en">
        <Title messages={messages} />
      </I18nProvider>,
    )
    expect(screen.getByRole('heading', { name: 'Money' })).toBeInTheDocument()
  })

  it('renders again when a text read in English meanwhile arrives', async () => {
    const { messages, release } = lazyDictionary({ title: 'Accounts' }, { title: 'Счета' })
    render(
      <I18nProvider initialLocale="ru">
        <Label messages={messages} />
      </I18nProvider>,
    )
    expect(screen.getByText('Accounts')).toBeInTheDocument()
    release()
    expect(await screen.findByText('Счета')).toBeInTheDocument()
  })

  it('keeps the screen of the old language until the new one has loaded', async () => {
    const { messages, release } = lazyDictionary({ title: 'Money' }, { title: 'Деньги' })
    render(
      <I18nProvider initialLocale="en">
        <Suspense fallback={<p>loading</p>}>
          <Title messages={messages} />
          <SwitchTo locale="ru" />
        </Suspense>
      </I18nProvider>,
    )
    await act(async () => screen.getByRole('button', { name: 'ru' }).click())
    expect(screen.getByRole('heading', { name: 'Money' })).toBeInTheDocument()
    expect(screen.queryByText('loading')).toBeNull()
    await act(async () => {
      release()
      await preload('ru')
    })
    expect(await screen.findByRole('heading', { name: 'Деньги' })).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('ru')
  })

  it('lets the last switch win while a locale is loading', async () => {
    const { messages, release } = lazyDictionary({ title: 'Money' }, { title: 'Деньги' })
    render(
      <I18nProvider initialLocale="en">
        <Title messages={messages} />
        <SwitchTo locale="ru" />
        <SwitchTo locale="en" />
      </I18nProvider>,
    )
    await act(async () => screen.getByRole('button', { name: 'ru' }).click())
    await act(async () => screen.getByRole('button', { name: 'en' }).click())
    await act(async () => {
      release()
      await preload('ru')
    })
    expect(screen.getByRole('heading', { name: 'Money' })).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('en')
  })

  it('sets <html lang> and points the web app manifest at the locale', async () => {
    const link = document.createElement('link')
    link.rel = 'manifest'
    link.href = '/manifest.json'
    document.head.append(link)
    render(
      <I18nProvider initialLocale="ru">
        <SwitchTo locale="en" />
      </I18nProvider>,
    )
    expect(document.documentElement.lang).toBe('ru')
    expect(link.getAttribute('href')).toBe('/manifest.ru.json')
    await act(async () => screen.getByRole('button', { name: 'en' }).click())
    expect(document.documentElement.lang).toBe('en')
    expect(link.getAttribute('href')).toBe('/manifest.json')
  })
})

describe('format helpers', () => {
  it('maps UI locales to Intl locales, the reference for anything else', () => {
    expect(intlLocale('ru')).toBe('ru-RU')
    expect(intlLocale('en')).toBe('en-GB')
    // As `locale === 'ru' ? 'ru-RU' : 'en-GB'` answered.
    expect(intlLocale('xx')).toBe('en-GB')
  })

  it('gives the plural category and the dictionaries’ three forms', () => {
    expect([1, 2, 5, 21, 1.5].map((n) => pluralCategory('ru', n))).toEqual([
      'one',
      'few',
      'many',
      'one',
      'other',
    ])
    expect([1, 2, 5].map((n) => pluralCategory('en', n))).toEqual(['one', 'other', 'other'])
    expect([1, 3, 11, 1.5].map((n) => pluralForm('ru', n))).toEqual(['one', 'few', 'many', 'many'])
    expect([1, 3].map((n) => pluralForm('en', n))).toEqual(['one', 'many'])
  })

  it('writes decimals with the locale’s mark', () => {
    expect(decimalMark('ru')).toBe(',')
    expect(decimalMark('en')).toBe('.')
    expect(localizeDecimal('12.50', 'ru')).toBe('12,50')
    expect(localizeDecimal('12.50', 'en')).toBe('12.50')
    expect(localizeDecimal('-7', 'ru')).toBe('-7')
    // As `locale === 'ru' ? v.replace('.', ',') : v` answered.
    expect(localizeDecimal('12.50', 'xx')).toBe('12.50')
  })
})
