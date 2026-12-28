import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../../../lib/i18n'
import { downloadBatchPause, streamPause } from '../../../api/client'
import { FilesActions } from './FilesActions'
import type { FileRow } from './files'
import type { Content, Scope } from './queue'
import { planFileJobs } from './fileJobs'

// FilesActions calls useConfirm() unconditionally, so the dialog context is
// mocked at the source; the explicit `confirm` prop under test stays real.
const mocks = vi.hoisted(() => ({ confirm: vi.fn() }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => mocks.confirm }))
vi.mock('../../../api/client', () => ({ downloadBatchPause: vi.fn(), streamPause: vi.fn(), streamResume: vi.fn() }))
// Subset-aware: an EMPTY parent subset yields NO job — never a blind command.

const hash = 'a'.repeat(40)
const whole = { id: 9, infoHash: hash, fileIndex: -2, name: 'WholeTorrent', status: 'downloading', fileSize: 100, bytesDownloaded: 1, progress: 0.01 } as never
const child = (i: number): FileRow => ({
  id: 'local:9:' + i, kind: 'local', name: 'f' + i, parentName: 'WholeTorrent', hash, state: 'downloading',
  size: 50, progress: 10, parent: 'torrent', files: [whole], downloadId: 9, fileIndex: i,
})

type ConfirmOpts = { title: string; message: string; destructive?: boolean; confirmLabel: string }
const confirm = mocks.confirm as unknown as { mock: { calls: ConfirmOpts[][] } } & {
  mockResolvedValue: (v: boolean) => unknown
  mockResolvedValueOnce: (v: boolean) => unknown
}

beforeEach(async () => {
  await i18n.changeLanguage('pt')
  confirm.mockResolvedValue(true)
})
afterEach(() => { cleanup(); vi.clearAllMocks(); localStorage.clear() })

const scope = {
  items: [whole],
  torrents: [{ infoHash: hash, status: 'seeding' }], // live swarm the completed-file warning needs
  drive: { items: [], packs: [], reload: vi.fn() },
} as unknown as Scope
const content = { activeTab: 'all' } as unknown as Content

it('names the affected whole torrents in the confirm dialog before any job runs', async () => {
  const refresh = vi.fn()
  render(<FilesActions rows={[child(0), child(1)]} scope={scope} content={content} disabled={false} refresh={refresh} confirm={confirm as never}/>)
  const pause = screen.getByRole('button', { name: 'Pausar torrent' })
  expect(pause).not.toBeDisabled()
  fireEvent.click(pause)
  expect(confirm.mock.calls).toHaveLength(1)
  const message = confirm.mock.calls[0][0].message
  expect(message).toContain('WholeTorrent')
  expect(message).toContain(i18n.t('manager.groupNote', { names: '' }).split(':')[0])
  await waitFor(() => expect(refresh).toHaveBeenCalled())
})

it('runs one deduped batch job for the whole torrent, not one per child', async () => {
  const refresh = vi.fn()
  render(<FilesActions rows={[child(0), child(1), child(2)]} scope={scope} content={content} disabled={false}
    refresh={refresh} confirm={confirm as never}/>)
  fireEvent.click(screen.getByRole('button', { name: 'Pausar torrent' }))
  await waitFor(() => expect(downloadBatchPause).toHaveBeenCalledTimes(1))
  expect(downloadBatchPause).toHaveBeenCalledWith([9])
})

it('keeps the H&R warning and the Drive seed note like the classic actions', () => {
  confirm.mockResolvedValueOnce(false)
  const risky: FileRow = { ...child(0), risk: true }
  const drive: FileRow = { ...child(0), id: 'drive:x', kind: 'drive', parent: 'pack', name: 'D', nodes: ['n'] }
  render(<FilesActions rows={[risky, drive]} scope={scope} content={content} disabled={false} refresh={vi.fn()} confirm={confirm as never}/>)
  fireEvent.click(screen.getByRole('button', { name: 'Pausar torrent' }))
  const message = confirm.mock.calls[0][0].message
  expect(message).toContain(i18n.t('downloads.page.hrSummary'))
  expect(message).toContain(i18n.t('manager.pauseDrive'))
})

it('hides itself entirely for read-only views', () => {
  render(<FilesActions rows={[child(0)]} scope={scope} content={content} disabled refresh={vi.fn()} confirm={confirm as never}/>)
  expect(screen.queryByRole('button')).toBeNull()
})

it('runs jobs produced by planFileJobs (stream pause once per torrent)', async () => {
  const stream: FileRow = {
    id: 'stream:' + hash + ':0', kind: 'stream', name: 's', parentName: 'S', hash, state: 'paused',
    size: 1, progress: 0, parent: 'torrent', files: [], live: { infoHash: hash, status: 'seeding' } as never,
  }
  const jobs = planFileJobs([stream], scope, [], 'pause')
  expect(jobs.jobs).toHaveLength(1) // empty local/drive subsets contribute nothing; the live stream is commanded once
  expect(jobs.groups).toEqual(['S'])
  await jobs.jobs[0]()
  expect(streamPause).toHaveBeenCalledTimes(1)
  expect(streamPause).toHaveBeenCalledWith(hash)
})

it('disables every action when the selection has no operable target', () => {
  const orphan: FileRow = {
    id: 'drive:orphan', kind: 'drive', name: 'Orphan', parentName: 'Orphan', hash,
    state: 'downloading', size: 10, progress: 0, parent: 'pack', files: [],
  }
  render(<FilesActions rows={[orphan]} scope={scope} content={content} disabled={false} refresh={vi.fn()} confirm={confirm as never}/>)
  for (const name of [i18n.t('manager.pause'), i18n.t('manager.resume'), i18n.t('manager.seed')]) {
    expect(screen.getByRole('button', { name })).toBeDisabled()
  }
})

it('warns that pausing a completed file stops its live torrent (effective command)', () => {
  const done: FileRow = {
    id: 'local:8:0', kind: 'local', name: 'done.mkv', parentName: 'WholeTorrent', hash,
    state: 'completed', size: 100, progress: 100, parent: 'file',
    files: [{ id: 9, infoHash: hash, fileIndex: -2, name: 'WholeTorrent', status: 'completed', fileSize: 100, bytesDownloaded: 1, progress: 1 } as never],
  }
  render(<FilesActions rows={[done]} scope={scope} content={content} disabled={false} refresh={vi.fn()} confirm={confirm as never}/>)
  fireEvent.click(screen.getByRole('button', { name: 'Pausar torrent' }))
  const message = confirm.mock.calls[0][0].message
  expect(message).toContain(i18n.t('manager.streamNote', { total: 1 }).split(' ').slice(0, 2).join(' '))
})

it('says "torrent" only when a chosen file belongs to a whole-torrent download', () => {
  const single = { ...child(0), parent: 'file' as const }
  const bar = (rows: FileRow[]) => <FilesActions rows={rows} scope={scope} content={content} disabled={false} refresh={vi.fn()}/>
  const view = render(bar([single]))
  const labels = () => screen.getAllByRole('button').map(b => b.textContent)
  expect(labels()).toEqual(['Retomar', 'Pausar', 'Semear'])
  view.rerender(bar([single, child(1)]))
  expect(labels()).toEqual(['Retomar torrent', 'Pausar torrent', 'Semear torrent'])
})

import { GoalContext } from '../../../lib/seedGoals'

it('checks only effective file parents and streams before executing any job', async () => {
  const warning = vi.fn(async () => '31 h')
  const stream = { ...child(0), id: 'live', files: [], kind: 'stream' as const, hash: 'live', live: { status: 'seeding' } as never }
  const ignored = { ...stream, id: 'edge', hash: 'edge', live: undefined }
  confirm.mockResolvedValueOnce(false)
  render(<GoalContext.Provider value={{ warning } as never}>
    <FilesActions rows={[child(0), child(1), stream, ignored]} scope={scope} content={content} disabled={false} refresh={vi.fn()} />
  </GoalContext.Provider>)
  fireEvent.click(screen.getByRole('button', { name: 'Pausar torrent' }))
  await waitFor(() => expect(confirm.mock.calls[0]?.[0].message).toContain('31 h'))
  expect(warning).toHaveBeenCalledWith([whole, expect.objectContaining({ infoHash: 'live' })])
  expect(downloadBatchPause).not.toHaveBeenCalled()
  expect(streamPause).not.toHaveBeenCalled()
})
