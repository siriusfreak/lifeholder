import { screen } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { FormDrawer } from './FormDrawer.tsx'
import { TextField } from './TextField.tsx'
import { renderKit } from './testing.tsx'

function Demo({ onSave }: { onSave: (name: string) => void }) {
  const [open, setOpen] = useState(true)
  const [name, setName] = useState('')
  return (
    <FormDrawer
      open={open}
      onClose={() => setOpen(false)}
      kind="Подписка"
      title="Новая подписка"
      onSubmit={() => onSave(name)}
      error={name === 'x' ? 'Не получилось' : undefined}
      testId="form"
    >
      <TextField label="Название" value={name} onChange={setName} />
    </FormDrawer>
  )
}

describe('FormDrawer', () => {
  it('is a dialog named by its title that saves with the button and with ⌘↵', async () => {
    const save = vi.fn()
    const { user } = renderKit(<Demo onSave={save} />)
    const dialog = screen.getByRole('dialog', { name: 'Новая подписка' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(dialog).toHaveTextContent('Подписка')
    await user.type(screen.getByLabelText('Название'), 'Muster Zeitung')
    await user.click(screen.getByRole('button', { name: /Сохранить/ }))
    expect(save).toHaveBeenLastCalledWith('Muster Zeitung')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    expect(save).toHaveBeenCalledTimes(2)
  })

  it('drops a second ⌘↵ while the first save is still running', async () => {
    let finish = () => {}
    const save = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          finish = resolve
        }),
    )
    const { user } = renderKit(
      <FormDrawer open onClose={() => {}} title="Новый долг" onSubmit={save}>
        <TextField label="Кто" value="Boris" onChange={() => {}} />
      </FormDrawer>,
    )
    await user.click(screen.getByLabelText('Кто'))
    await user.keyboard('{Meta>}{Enter}{Enter}{/Meta}')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    expect(save).toHaveBeenCalledTimes(1)
    finish()
    await new Promise((r) => setTimeout(r, 0))
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    expect(save).toHaveBeenCalledTimes(2)
  })

  it('shows the form’s error and closes with Отмена', async () => {
    const { user } = renderKit(<Demo onSave={vi.fn()} />)
    await user.type(screen.getByLabelText('Название'), 'x')
    expect(screen.getByRole('alert')).toHaveTextContent('Не получилось')
    await user.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
