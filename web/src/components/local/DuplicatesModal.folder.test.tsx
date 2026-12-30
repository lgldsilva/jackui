import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { deferred } from '../../lib/deferred.testutil'

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../../api/http', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/http')>(), api: { get, post },
}))

import { DuplicatesModal } from './DuplicatesModal'

const file = (path: string) => ({ path, name: path, size: 1024 })
const groupOf = (...paths: string[]) => ({ data: { groups: [{ hash: paths[0], size: 1024, files: paths.map(file) }], remote: false } })
const modal = (mount: string, path: string) => <DuplicatesModal mount={mount} path={path} onClose={vi.fn()} onDeleted={vi.fn()} />
const box = (name: string) => screen.queryByRole('checkbox', { name: new RegExp(name) })
const button = () => screen.getByRole('button', { name: 'Check and delete' })

beforeEach(() => { vi.clearAllMocks() })
afterEach(cleanup)

async function pickedIn(mount: string, path: string) {
  get.mockResolvedValueOnce(groupOf('a.mkv', 'b.mkv'))
  const view = render(modal(mount, path))
  fireEvent.click(await screen.findByRole('checkbox', { name: /b\.mkv/ }))
  expect(button()).toBeEnabled()
  return view
}

// Regression: what was picked in one folder stayed picked in the next, and the button
// deleted it there: the same relative path may exist on the other disk.
it.each([['another disk', 'N', 'x'], ['another folder', 'M', 'y']])('%s starts with nothing picked', async (_, mount, path) => {
  const view = await pickedIn('M', 'x')
  const next = deferred<unknown>()
  get.mockReturnValueOnce(next.promise)
  view.rerender(modal(mount, path))
  expect(button()).toBeDisabled()
  fireEvent.click(button())
  await act(async () => { next.resolve(groupOf('a.mkv', 'b.mkv')) })
  expect(box('b\\.mkv')).not.toBeChecked()
  expect(button()).toBeDisabled()
  expect(post).not.toHaveBeenCalled()
})

it('nothing can be deleted after a search that failed', async () => {
  const view = await pickedIn('M', 'x')
  get.mockRejectedValueOnce(new Error('disk is gone'))
  view.rerender(modal('M', 'y'))
  expect(await screen.findByText('disk is gone')).toBeInTheDocument()
  expect(box('b\\.mkv')).toBeNull()
  expect(button()).toBeDisabled()
})
