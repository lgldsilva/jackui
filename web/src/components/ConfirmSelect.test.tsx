import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { runPadCommand } from './TvNavigation'
import { ConfirmSelect } from './ConfirmSelect'

const onConfirm = vi.fn()
const setup = () => render(
  <>
    <ConfirmSelect value="a" onConfirm={onConfirm} confirmLabel="Move" label="folder" instant="new">
      <option value="a">A</option><option value="b">B</option><option value="new">New</option>
    </ConfirmSelect>
    <button>next</button>
  </>,
)
const select = () => screen.getByRole<HTMLSelectElement>('combobox', { name: 'folder' })
const choose = (value: string) => fireEvent.change(select(), { target: { value } })

beforeEach(() => onConfirm.mockClear())
afterEach(cleanup)

it('writes only when the button is pressed', async () => {
  setup()
  expect(screen.queryByRole('button', { name: 'Move' })).toBeNull()
  choose('b')
  expect(select().value).toBe('b')
  expect(onConfirm).not.toHaveBeenCalled()
  await userEvent.click(screen.getByRole('button', { name: 'Move' }))
  expect(onConfirm.mock.calls).toEqual([['b']])
  expect(select()).toHaveFocus()
  expect(select().value).toBe('a') // until the owner says otherwise
})

it('choosing the current value again leaves nothing to confirm', () => {
  setup()
  choose('b')
  choose('a')
  expect(screen.queryByRole('button', { name: 'Move' })).toBeNull()
})

it('moving on drops the proposal; going to its button does not', async () => {
  setup()
  select().focus()
  choose('b')
  await userEvent.tab()
  expect(screen.getByRole('button', { name: 'Move' })).toHaveFocus()
  await userEvent.tab()
  expect(screen.getByText('next')).toHaveFocus()
  expect(select().value).toBe('a')
  expect(screen.queryByRole('button', { name: 'Move' })).toBeNull()
  expect(onConfirm).not.toHaveBeenCalled()
})

it('losing focus to nothing (Safari, another window) keeps it', () => {
  setup()
  choose('b')
  fireEvent.blur(select(), { relatedTarget: null })
  expect(screen.getByRole('button', { name: 'Move' })).toBeInTheDocument()
})

it('an option that writes nothing applies at once', () => {
  setup()
  choose('new')
  expect(onConfirm.mock.calls).toEqual([['new']])
})

it('gamepad A without a picker only steps the proposal', () => {
  setup()
  select().focus()
  runPadCommand({ kind: 'select' })
  expect(onConfirm).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'Move' })).toBeInTheDocument()
})
