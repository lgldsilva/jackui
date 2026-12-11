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

describe('useDriveDirectSubmit', () => {
  it('creates one publication per selected file and summarises failures', async () => {
    vi.mocked(pubApi.publishDirect).mockImplementation(async (req) => {
      if (req.fileIndex === 2) throw axiosErr(409, 'private torrent refused')
      return {} as pubApi.Publication
    })
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([0, 2]), dest })
    expect(pubApi.publishDirect).toHaveBeenCalledTimes(2)
    expect(pubApi.publishDirect).toHaveBeenCalledWith({ magnet: result.magnetUri, infoHash: hash, fileIndex: 0, ...dest })
    expect(out.created).toBe(1)
    expect(out.failed).toBe(1)
    expect(out.error).toBe(i18n.t('publication.direct.partialFailed', { failed: 1, total: 2, reason: 'private torrent refused' }))
  })

  it('passes seed to every created publication when asked', async () => {
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files, selected: new Set([0, 1]), dest, seed: true })
    expect(out.created).toBe(2)
    expect(pubApi.publishDirect).toHaveBeenCalledTimes(2)
    for (const [req] of vi.mocked(pubApi.publishDirect).mock.calls) expect(req).toMatchObject({ seed: true })
  })

  it('sends the picked node with every publication and leaves automatic out', async () => {
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    await hook.current({ result, files, selected: new Set([0, 1]), dest, node: 'arm' })
    expect(vi.mocked(pubApi.publishDirect).mock.calls.map(([req]) => req.targetNodeId)).toEqual(['arm', 'arm'])
    vi.mocked(pubApi.publishDirect).mockClear()
    await hook.current({ result, files, selected: new Set([0]), dest })
    expect(vi.mocked(pubApi.publishDirect).mock.calls[0][0]).not.toHaveProperty('targetNodeId')
  })

  it('refuses more than the cap without calling the server', async () => {
    const many = Array.from({ length: 501 }, (_, i) => ({ index: i, path: `${i}`, size: 1 }) as StreamFile)
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files: many, selected: new Set(many.map(f => f.index)), dest })
    expect(out).toEqual({ created: 0, failed: 0, destLabel: expect.any(String), error: i18n.t('publication.direct.validation.tooMany', { max: 500 }) })
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('publishes a 500-file season pack and reports progress up to the total', async () => {
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    const pack = Array.from({ length: 500 }, (_, i) => ({ index: i, path: `S01E${i}.mkv`, size: 1 }) as StreamFile)
    const progress: [number, number][] = []
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({
      result, files: pack, selected: new Set(pack.map(f => f.index)), dest,
      onProgress: (done, total) => progress.push([done, total]),
    })
    expect(out).toMatchObject({ created: 500, failed: 0, error: null })
    expect(pubApi.publishDirect).toHaveBeenCalledTimes(500)
    expect(progress[0]).toEqual([0, 500])
    expect(progress.at(-1)).toEqual([500, 500])
    expect(progress).toHaveLength(501)
  })

  it('reports a total failure with the mapped reason', async () => {
    vi.mocked(pubApi.publishDirect).mockRejectedValue(axiosErr(503))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result: { ...result, magnetUri: '' } as SearchResult, files, selected: new Set([1]), dest })
    expect(pubApi.publishDirect).toHaveBeenCalledWith(expect.objectContaining({ magnet: `magnet:?xt=urn:btih:${hash}` }))
    expect(out.created).toBe(0)
    expect(out.error).toBe(i18n.t('publication.direct.allFailed', { reason: i18n.t('publication.direct.errors.readOnly') }))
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
    vi.mocked(pubApi.publishDirect).mockReset()
      .mockResolvedValueOnce({} as pubApi.Publication)
      .mockRejectedValueOnce(axiosErr(503))
    await act(async () => { await hook.current({ result, files, selected: new Set([0, 1]), dest }) })
    expect(seen.at(-1)).toBe(2)
  })
})
