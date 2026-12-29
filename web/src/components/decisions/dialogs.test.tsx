import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderKit } from '../../ui/kit/testing.tsx'
import { EditDialog, editLeaves } from './dialogs.tsx'

const schema = {
  type: 'object',
  properties: {
    ids: { type: 'array', items: { type: 'string', format: 'uuid' } },
    op: {
      type: 'object',
      properties: {
        kind: { type: 'string', enum: ['set_category', 'set_tax_tag'] },
        category: { type: 'string', enum: ['groceries', 'leisure'] },
      },
    },
    limit: { type: 'integer' },
  },
}

const params = {
  ids: ['a', 'b', 'c'],
  op: { kind: 'set_category', category: 'groceries' },
  limit: 5,
}

describe('EditDialog', () => {
  it('turns an object param into its properties, from the schema', () => {
    expect(editLeaves(params, schema).map((l) => l.path.join('.'))).toEqual([
      'ids',
      'op.kind',
      'op.category',
      'limit',
    ])
  })

  it('shows typed fields with the agent’s value, «Вернуть как было», and saves the params', async () => {
    const onSave = vi.fn(async () => {})
    const { user } = renderKit(
      <EditDialog
        planTitle="Правка транзакций"
        params={params}
        schema={schema}
        fieldLabel={(k) => ({ category: 'Категория', kind: 'Что сделать', ids: 'Записи' })[k] ?? k}
        valueLabel={(f, v) =>
          f === 'category' ? { groceries: 'Продукты', leisure: 'Досуг' }[v] : undefined
        }
        onSave={onSave}
        onClose={() => {}}
      />,
    )
    const dialog = await screen.findByRole('dialog', { name: 'Изменить план' })
    // No raw JSON: the ids are a count, the op's fields are choices.
    expect(within(dialog).queryByText(/\(JSON\)/)).toBeNull()
    expect(dialog).toHaveTextContent('записей: 3')
    expect(dialog).toHaveTextContent('значение агента: Продукты')
    await user.click(within(dialog).getByRole('button', { name: /Категория/ }))
    await user.click(await screen.findByRole('option', { name: 'Досуг' }))
    expect(within(dialog).getByRole('button', { name: 'Вернуть как было' })).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Сохранить как новый план' }))
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith({
        ids: ['a', 'b', 'c'],
        op: { kind: 'set_category', category: 'leisure' },
        limit: 5,
      }),
    )
  })
})
