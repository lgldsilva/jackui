import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { deferred } from '../../lib/deferred.testutil'

// Only the network is faked: what goes out and what comes back is the contract.
const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../../api/http', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/http')>(), api: { get, post },
}))

import { DuplicatesModal } from './DuplicatesModal'

const file = (path: string) => ({ path, name: path, size: 1024 })
const groups = [
  { hash: 'h1', size: 1024, files: [file('a.mkv'), file('b.mkv'), file('c.mkv')] },
  { hash: 'h2', size: 1024, files: [file('d.mkv'), file('e.mkv')] },
]
const onDeleted = vi.fn()
const onClose = vi.fn()

async function open(remote = false) {
  get.mockResolvedValue({ data: { groups, remote } })
  const view = render(<DuplicatesModal mount="M" path="" onClose={onClose} onDeleted={onDeleted} />)
  await screen.findByText('a.mkv', { selector: '.text-sm' })
  return view
}
const pick = (name: string) => fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(name) }))
const remove = () => fireEvent.click(screen.getByRole('button', { name: 'Check and delete' }))
const deletes = (path: string) => ({ data: { deleted: 1, deletedPaths: [path], refused: [] } })
const refuses = (path: string, reason: string) => ({ data: { deleted: 0, deletedPaths: [], refused: [{ path, reason }] } })
const bodies = () => post.mock.calls.map(c => c[1])

beforeEach(() => { vi.clearAllMocks() })
afterEach(cleanup)

// Regression: the refusals the server sent back were dropped and the dialog
// closed as if everything had been deleted.
it('tells what was deleted and what was refused, with the reason', async () => {
  await open()
  pick('b.mkv')
  pick('c.mkv')
  post.mockResolvedValueOnce(deletes('b.mkv')).mockResolvedValueOnce(refuses('c.mkv', 'different'))
  remove()
  expect(await screen.findByText('1 duplicate(s) removed.')).toBeInTheDocument()
  const refused = screen.getByText('1 file(s) not deleted:').parentElement
  expect(refused).toHaveTextContent('c.mkv — its content differs from the file that stays')
  expect(bodies()).toEqual([
    { mount: 'M', paths: ['b.mkv'], keep: ['a.mkv'] },
    { mount: 'M', paths: ['c.mkv'], keep: ['a.mkv'] },
  ])
  expect(onClose).not.toHaveBeenCalled()
  expect(onDeleted).toHaveBeenCalledWith(1, false)
  expect(screen.queryByRole('checkbox', { name: /b\.mkv/ })).toBeNull()
  expect(screen.getByRole('checkbox', { name: /c\.mkv/ })).not.toBeChecked()
})

it('"keep one" names the copy that stays in each group', async () => {
  await open()
  fireEvent.click(screen.getByRole('button', { name: /except the first|extras|1st/i }))
  post.mockImplementation(async (_u, b) => deletes(b.paths[0]))
  remove()
  await screen.findByText('3 duplicate(s) removed.')
  expect(bodies().map(b => [b.paths[0], b.keep])).toEqual([['b.mkv', ['a.mkv']], ['c.mkv', ['a.mkv']], ['e.mkv', ['d.mkv']]])
  expect(screen.queryAllByRole('checkbox')).toHaveLength(0)
})

it('shows where the check is and accepts no other change meanwhile', async () => {
  await open()
  pick('b.mkv')
  pick('e.mkv')
  const first = deferred<unknown>()
  post.mockReturnValueOnce(first.promise).mockResolvedValueOnce(deletes('e.mkv'))
  remove()
  expect(await screen.findByText('Checking the content: 1 of 2…')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Check and delete' })).toBeDisabled()
  expect(screen.getByRole('checkbox', { name: /a\.mkv/ })).toBeDisabled()
  await act(async () => { first.resolve(deletes('b.mkv')) })
  expect(await screen.findByText('2 duplicate(s) removed.')).toBeInTheDocument()
})

it('an answer with an error keeps going; no answer stops and says it is unknown', async () => {
  await open()
  pick('b.mkv')
  pick('c.mkv')
  pick('e.mkv')
  post.mockRejectedValueOnce({ response: { status: 500 } }).mockRejectedValueOnce(new Error('Network Error'))
  remove()
  const list = (await screen.findByText('2 file(s) not deleted:')).parentElement
  expect(list).toHaveTextContent('b.mkv — the server could not delete it')
  expect(list).toHaveTextContent('e.mkv — the check stopped before')
  expect(screen.getByText(/^1 file\(s\) without an answer/).parentElement).toHaveTextContent('c.mkv — the server did not answer')
  expect(post).toHaveBeenCalledTimes(2)
})

// Regression: a proxy that gave up waiting read as "could not delete it", with the
// file, already gone, still on the list.
it.each([502, 504, 524])('a %i from the proxy is an unknown result, and the list is read again', async status => {
  await open()
  pick('b.mkv')
  pick('e.mkv')
  get.mockResolvedValue({ data: { groups: [groups[1]], remote: false } })
  post.mockRejectedValueOnce({ response: { status } })
  remove()
  expect((await screen.findByText(/^1 file\(s\) without an answer/)).parentElement).toHaveTextContent('b.mkv')
  expect(post).toHaveBeenCalledTimes(1)
  await waitFor(() => expect(screen.getByRole('checkbox', { name: /e\.mkv/ })).toBeInTheDocument())
  expect(screen.queryByRole('checkbox', { name: /b\.mkv/ })).toBeNull()
  expect(get).toHaveBeenCalledTimes(2)
  expect(onDeleted).toHaveBeenCalledWith(0, true)
})

it('a disk that stopped answering is an unknown result too, not a file that was kept', async () => {
  await open()
  pick('b.mkv')
  post.mockResolvedValueOnce(refuses('b.mkv', 'unsettled'))
  remove()
  const list = (await screen.findByText(/^1 file\(s\) without an answer/)).parentElement
  expect(list).toHaveTextContent('b.mkv — the disk stopped answering during the removal, so it could not be confirmed')
  expect(screen.queryByText(/not deleted:/)).toBeNull()
  expect(get).toHaveBeenCalledTimes(2)
  expect(onDeleted).toHaveBeenCalledWith(0, true)
})

it('tells that a deleted file left its download on the list', async () => {
  await open()
  pick('b.mkv')
  post.mockResolvedValueOnce({ data: { deletedPaths: ['b.mkv'], refused: [], unlisted: ['b.mkv'] } })
  remove()
  expect(await screen.findByText('1 duplicate(s) removed.')).toBeInTheDocument()
  expect(screen.getByText(/its download may still be listed/).parentElement).toHaveTextContent('b.mkv')
})

it('a reason this page does not know still reads as a refusal', async () => {
  await open()
  pick('b.mkv')
  post.mockResolvedValueOnce(refuses('b.mkv', 'brand_new'))
  remove()
  expect(await screen.findByText(/the server could not delete it/)).toBeInTheDocument()
})

it('closing the dialog cancels the check and sends nothing else', async () => {
  const view = await open()
  pick('b.mkv')
  pick('c.mkv')
  const first = deferred<unknown>()
  post.mockReturnValueOnce(first.promise)
  remove()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  const { signal } = post.mock.calls[0][2] as { signal: AbortSignal }
  expect(signal.aborted).toBe(false)
  view.unmount()
  expect(signal.aborted).toBe(true)
  await act(async () => { first.reject(new Error('canceled')) })
  expect(onDeleted).toHaveBeenCalledWith(0, true)
  expect(post).toHaveBeenCalledTimes(1)
})

it('on a remote disk it only informs', async () => {
  await open(true)
  expect(screen.getByText(/Nothing will be deleted from this screen/)).toBeInTheDocument()
  pick('b.mkv')
  expect(screen.getByRole('button', { name: 'Check and delete' })).toBeDisabled()
})
