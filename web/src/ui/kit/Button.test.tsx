import { screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Icon } from '../icons.tsx'
import { Button, ButtonLink, IconButton, IconToggle } from './Button.tsx'
import { renderKit } from './testing.tsx'

describe('Button', () => {
  it('is a button named by its text that presses by click, Enter and Space', async () => {
    const onPress = vi.fn()
    const { user } = renderKit(
      <Button variant="pri" size="sm" onPress={onPress}>
        Сохранить
      </Button>,
    )
    const b = screen.getByRole('button', { name: 'Сохранить' })
    expect(b).toHaveAttribute('type', 'button')
    expect(b).toHaveAttribute('data-variant', 'pri')
    expect(b).toHaveAttribute('data-size', 'sm')
    await user.click(b)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(onPress).toHaveBeenCalledTimes(3)
  })

  it('shows the focus ring for the keyboard only and does nothing when disabled', async () => {
    const onPress = vi.fn()
    const { user } = renderKit(
      <>
        <Button onPress={onPress}>Первая</Button>
        <Button isDisabled onPress={onPress}>
          Нельзя
        </Button>
      </>,
    )
    await user.tab()
    const first = screen.getByRole('button', { name: 'Первая' })
    expect(first).toHaveFocus()
    expect(first).toHaveAttribute('data-focus-visible', 'true')
    const off = screen.getByRole('button', { name: 'Нельзя' })
    expect(off).toBeDisabled()
    await user.click(off)
    expect(onPress).not.toHaveBeenCalled()
    await user.tab()
    expect(off).not.toHaveFocus()
  })

  it('marks a pending button busy and ignores presses on it', async () => {
    const onPress = vi.fn()
    const { user } = renderKit(
      <Button isPending onPress={onPress}>
        Удалить
      </Button>,
    )
    const b = screen.getByRole('button', { name: 'Удалить' })
    expect(b).toHaveAttribute('data-pending', 'true')
    await user.click(b)
    expect(onPress).not.toHaveBeenCalled()
  })
})

describe('IconButton and IconToggle', () => {
  it('takes its name from label, the icon stays hidden', async () => {
    const onPress = vi.fn()
    const { user } = renderKit(
      <IconButton label="Закрыть" icon={<Icon name="x" />} onPress={onPress} />,
    )
    await user.click(screen.getByRole('button', { name: 'Закрыть' }))
    expect(onPress).toHaveBeenCalledOnce()
  })

  it('a toggle reports aria-pressed', async () => {
    const { user } = renderKit(<IconToggle label="Скрыть суммы" icon={<Icon name="eyeOff" />} />)
    const b = screen.getByRole('button', { name: 'Скрыть суммы' })
    expect(b).toHaveAttribute('aria-pressed', 'false')
    await user.click(b)
    expect(b).toHaveAttribute('aria-pressed', 'true')
  })
})

describe('ButtonLink', () => {
  it('is a link that navigates inside the app', async () => {
    const { user } = renderKit(<ButtonLink href="/money">Все транзакции</ButtonLink>)
    const link = screen.getByRole('link', { name: 'Все транзакции' })
    expect(link).toHaveAttribute('href', '/money')
    await user.click(link)
    expect(screen.getByTestId('location')).toHaveTextContent('/money')
  })

  it('keeps a URL of another scheme as written instead of making it an app path', () => {
    renderKit(<ButtonLink href="webcal://lifeholder.test/ics/a.ics">Открыть</ButtonLink>, {
      path: '/system/settings',
    })
    expect(screen.getByRole('link', { name: 'Открыть' })).toHaveAttribute(
      'href',
      'webcal://lifeholder.test/ics/a.ics',
    )
  })
})
