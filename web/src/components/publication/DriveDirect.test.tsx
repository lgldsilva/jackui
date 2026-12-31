import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, renderHook, screen, cleanup, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import i18n from '../../lib/i18n'
import pt from '../../locales/pt.json'
import en from '../../locales/en.json'
import type { SearchResult, StreamFile } from '../../api/client'
import * as pubApi from '../../api/publication'
import DownloadDestinationPicker from '../DownloadDestinationPicker'
import { PublicationProvider, usePublication } from './PublicationContext'
import { useDriveDirectSubmit } from './useDriveDirectSubmit'

vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
  listPublicationNodes: vi.fn(),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
  cancelPublication: vi.fn(),
}))
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
    downloadDestBrowse: vi.fn(async () => ({ dirs: [] })),
    streamAdd: vi.fn(),
  }
})

const dest = { accountId: 'me@example.com', logicalId: 'library' }
const hash = 'a'.repeat(40)
const result = { title: 'Pack', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}&tr=x` } as SearchResult
const files = [0, 1, 2].map(i => ({ index: i, path: `f${i}.mkv`, size: 10 }) as StreamFile)

function axiosErr(status: number, error?: string) {
  const res = { status, data: error ? { error } : {}, statusText: '', headers: {}, config: { headers: new AxiosHeaders() } }
  return new AxiosError('x', 'ERR', undefined, undefined, res)
}

beforeEach(() => {
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([dest])
  vi.mocked(pubApi.listPublicationNodes).mockReset().mockResolvedValue(null)
  vi.mocked(pubApi.publishDirect).mockReset()
  vi.mocked(pubApi.publishDirectBatch).mockReset()
  vi.mocked(pubApi.getBatchJob).mockReset()
  vi.mocked(pubApi.cancelPublication).mockReset()
})
afterEach(cleanup)

describe('DownloadDestinationPicker with Drive', () => {
  it('groups homelab folders and Drive destinations and emits the Drive choice', async () => {
    const onChange = vi.fn()
    render(<DownloadDestinationPicker onChange={onChange} />)
    const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
    expect(screen.getByRole('group', { name: i18n.t('downloads.dest.homelabGroup') })).toBeInTheDocument()
    await userEvent.setup().selectOptions(screen.getByRole('combobox'), option)
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith({ destBase: '', destSubdir: '', drive: dest, seed: false, node: '' }))
  })

  it('offers the seed checkbox only for a seedable Drive destination', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ ...dest, seedable: true }, { accountId: 'x', logicalId: 'plain' }])
    const onChange = vi.fn()
    render(<DownloadDestinationPicker onChange={onChange} />)
    const user = userEvent.setup()
    const seedLabel = i18n.t('downloads.dest.driveSeed')
    await user.selectOptions(screen.getByRole('combobox'), await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'plain' }) }))
    expect(screen.queryByRole('checkbox', { name: seedLabel })).toBeNull()
    await user.selectOptions(screen.getByRole('combobox'), screen.getByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) }))
    const box = screen.getByRole('checkbox', { name: seedLabel })
    expect(box).not.toBeChecked()
    await user.click(box)
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith({ destBase: '', destSubdir: '', drive: dest, seed: true, node: '' }))
  })

  it('offers the execution node choice for a Drive destination and emits the picked node', async () => {
    vi.mocked(pubApi.listPublicationNodes).mockResolvedValue([
      { id: 'homelab', online: true, lastSeen: '2026-12-10T00:00:00Z', self: true },
      { id: 'arm', online: true, lastSeen: '2026-12-10T00:00:00Z', self: false },
      { id: 'old', online: false, lastSeen: '2026-11-01T00:00:00Z', self: false },
    ])
    const onChange = vi.fn()
    render(<DownloadDestinationPicker onChange={onChange} />)
    const user = userEvent.setup()
    const nodeLabel = i18n.t('downloads.dest.nodeLabel')
    await screen.findByRole('option', { name: 'Media' })
    expect(screen.queryByRole('combobox', { name: nodeLabel })).toBeNull()
    expect(pubApi.listPublicationNodes).not.toHaveBeenCalled()
    await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }),
      await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) }))
    const nodeSelect = await screen.findByRole('combobox', { name: nodeLabel })
    const names = Array.from((nodeSelect as HTMLSelectElement).options).map(o => o.text)
    expect(names).toEqual([
      i18n.t('downloads.dest.nodeAuto'),
      i18n.t('downloads.dest.nodeOnline', { node: 'arm' }),
      i18n.t('downloads.dest.nodeSelfOnline', { node: 'homelab' }),
      i18n.t('downloads.dest.nodeOffline', { node: 'old' }),
    ])
    await user.selectOptions(nodeSelect, 'arm')
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith({ destBase: '', destSubdir: '', drive: dest, seed: false, node: 'arm' }))
    // Back to a homelab folder: no node choice, and the pick is not sent.
    await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), 'Media')
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ destBase: '/mnt/media', drive: null, node: '' })))
    expect(screen.queryByRole('combobox', { name: nodeLabel })).toBeNull()
  })

  it('offers no node choice when the server lists none', async () => {
    vi.mocked(pubApi.listPublicationNodes).mockRejectedValue(new Error('boom'))
    render(<DownloadDestinationPicker onChange={vi.fn()} />)
    await userEvent.setup().selectOptions(screen.getByRole('combobox'),
      await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) }))
    await waitFor(() => expect(pubApi.listPublicationNodes).toHaveBeenCalled())
    expect(screen.queryByRole('combobox', { name: i18n.t('downloads.dest.nodeLabel') })).toBeNull()
  })

  it('labels the Drive destination as a direct upload, apart from homelab mounts', () => {
    expect(pt.downloads.dest.driveOption).toBe('Google Drive · {{name}} (envio direto)')
    expect(en.downloads.dest.driveOption).toBe('Google Drive · {{name}} (direct upload)')
    expect(pt.downloads.dest.homelabGroup).not.toMatch(/Drive/)
  })

  it('offers no Drive group when the feature is off', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue(null)
    render(<DownloadDestinationPicker onChange={vi.fn()} />)
    await screen.findByRole('option', { name: 'Media' })
    expect(screen.queryByRole('group', { name: i18n.t('downloads.dest.driveGroup') })).toBeNull()
  })
})

function job(over: Partial<pubApi.BatchJob> = {}): pubApi.BatchJob {
  return {
    id: 'batch-1', status: 'finished', total: 2, done: 2, created: 2, existing: 0, skipped: 0, failed: 0,
    startedAt: '2026-12-11T00:00:00Z', ...over,
  }
}

describe('useDriveDirectSubmit', () => {
  it('publishes a single file with one request', async () => {
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([2]), dest, seed: true, node: 'arm' })
    expect(pubApi.publishDirect).toHaveBeenCalledWith({ magnet: result.magnetUri, infoHash: hash, fileIndex: 2, ...dest, seed: true, targetNodeId: 'arm' })
    expect(pubApi.publishDirectBatch).not.toHaveBeenCalled()
    expect(out).toMatchObject({ created: 1, failed: 0, error: null })
  })

  it('hands several files to the server as one batch, listing a subset', async () => {
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job())
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([2, 0]), dest, seed: true, node: 'arm' })
    expect(pubApi.publishDirectBatch).toHaveBeenCalledWith({
      magnet: result.magnetUri, infoHash: hash, ...dest, fileIndices: [0, 2], seed: true, targetNodeId: 'arm',
    })
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
    expect(out).toMatchObject({ created: 2, failed: 0, error: null })
  })

  it('asks for the whole torrent without listing 14,140 indices and follows the job to the end', async () => {
    const pack = Array.from({ length: 14_140 }, (_, i) => ({ index: i, path: `d/${i}.jpg`, size: 1 }) as StreamFile)
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ status: 'running', total: 0, done: 0, created: 0 }))
    vi.mocked(pubApi.getBatchJob)
      .mockResolvedValueOnce(job({ status: 'running', total: 14_140, done: 5000, created: 5000 }))
      .mockResolvedValueOnce(job({ status: 'finished', total: 14_140, done: 14_140, created: 14_000, existing: 139, skipped: 1 }))
    vi.useFakeTimers({ shouldAdvanceTime: true, advanceTimeDelta: 200 })
    try {
      const progress: [number, number][] = []
      const { result: hook } = renderHook(() => useDriveDirectSubmit())
      const out = await hook.current({
        result, files: pack, selected: new Set(pack.map(f => f.index)), dest,
        onProgress: (done, total) => progress.push([done, total]),
      })
      const [req] = vi.mocked(pubApi.publishDirectBatch).mock.calls[0]
      expect(req).toMatchObject({ all: true })
      expect(req).not.toHaveProperty('fileIndices')
      expect(progress).toEqual([[0, 14_140], [5000, 14_140], [14_140, 14_140]])
      expect(out).toMatchObject({ created: 14_139, failed: 0, error: null })
    } finally {
      vi.useRealTimers()
    }
  })

  it('reports the files the server refused with its first reason', async () => {
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ created: 1, failed: 1, firstError: 'source not ready' }))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([0, 1]), dest })
    expect(out.created).toBe(1)
    expect(out.failed).toBe(1)
    expect(out.error).toBe(i18n.t('publication.direct.partialFailed', { failed: 1, total: 2, reason: 'source not ready' }))
  })

  it('says how far an aborted batch got and that asking again resumes it', async () => {
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ status: 'aborted', total: 3, done: 1, created: 1, error: 'cancelled' }))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([0, 1, 2]), dest })
    expect(out.error).toBe(i18n.t('publication.direct.batchAborted', { done: 1, total: 3, reason: 'cancelled' }))
  })

  it('counts only what the server confirmed when it loses sight of a batch', async () => {
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ status: 'running', total: 2, done: 0, created: 0 }))
    vi.mocked(pubApi.getBatchJob).mockRejectedValue(new Error('network'))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([0, 1]), dest })
    expect(out).toMatchObject({ created: 0, failed: 0, detached: true, error: i18n.t('publication.direct.batchDetached') })
  }, 20_000)

  it('maps a refused batch request to the shared reasons', async () => {
    vi.mocked(pubApi.publishDirectBatch).mockRejectedValue(axiosErr(503))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result: { ...result, magnetUri: '' } as SearchResult, files, selected: new Set([0, 1]), dest })
    expect(pubApi.publishDirectBatch).toHaveBeenCalledWith(expect.objectContaining({ magnet: `magnet:?xt=urn:btih:${hash}` }))
    expect(out.created).toBe(0)
    expect(out.error).toBe(i18n.t('publication.direct.allFailed', { reason: i18n.t('publication.direct.errors.readOnly') }))
  })

  it('refuses an empty selection without calling the server', async () => {
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set(), dest })
    expect(out.error).toBe(i18n.t('publication.direct.validation.empty'))
    expect(pubApi.publishDirectBatch).not.toHaveBeenCalled()
  })
})

describe('useDriveDirectSubmit — publication list refresh', () => {
  // The Downloads list polls slowly when idle, so a publication created from a
  // modal must bump the context version to reload it now.
  function wrapper(seen: number[]) {
    return function Wrapper({ children }: { readonly children: React.ReactNode }) {
      return (
        <PublicationProvider>
          <VersionProbe seen={seen} />
          {children}
        </PublicationProvider>
      )
    }
  }
  function VersionProbe({ seen }: { readonly seen: number[] }) {
    seen.push(usePublication()?.version ?? -1)
    return null
  }

  it('bumps once when publications were created and never on failure', async () => {
    const seen: number[] = []
    const { result: hook } = renderHook(() => useDriveDirectSubmit(), { wrapper: wrapper(seen) })
    // -1 until the destination list resolves, then the initial version 0.
    await waitFor(() => expect(seen.at(-1)).toBe(0))

    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    await act(async () => { await hook.current({ result, files, selected: new Set([0]), dest }) })
    expect(seen.at(-1)).toBe(1)

    vi.mocked(pubApi.publishDirect).mockRejectedValue(axiosErr(503))
    await act(async () => { await hook.current({ result, files, selected: new Set([0]), dest }) })
    expect(seen.at(-1)).toBe(1)

    // A partial batch still created something: it must reload too.
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ created: 1, failed: 1, firstError: 'x' }))
    await act(async () => { await hook.current({ result, files, selected: new Set([0, 1]), dest }) })
    expect(seen.at(-1)).toBe(2)
  })
})
