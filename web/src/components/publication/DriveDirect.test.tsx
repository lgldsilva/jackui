import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, renderHook, screen, cleanup, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import i18n from '../../lib/i18n'
import type { SearchResult, StreamFile } from '../../api/client'
import * as pubApi from '../../api/publication'
import DownloadDestinationPicker from '../DownloadDestinationPicker'
import { useDriveDirectSubmit } from './useDriveDirectSubmit'
import { PublicationRow } from './PublicationRow'

vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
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
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith({ destBase: '', destSubdir: '', drive: dest }))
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
    expect(out.error).toBe(i18n.t('publication.direct.partialFailed', { failed: 1, total: 2, reason: 'private torrent refused' }))
  })

  it('refuses more than the cap without calling the server', async () => {
    const many = Array.from({ length: 51 }, (_, i) => ({ index: i, path: `${i}`, size: 1 }) as StreamFile)
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const out = await hook.current({ result, files: many, selected: new Set(many.map(f => f.index)), dest })
    expect(out).toEqual({ created: 0, destLabel: expect.any(String), error: i18n.t('publication.direct.validation.tooMany', { max: 50 }) })
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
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

describe('PublicationRow', () => {
  const pub: pubApi.Publication = {
    id: 'p1', state: 'publishing', accountId: dest.accountId, logicalId: 'library', assetId: `torrent:${hash}:1`,
    contentSize: 200, name: 'Movie.mkv', sourceMode: 'swarm', progressBytes: 50, createdAt: '', updatedAt: '',
  }

  it('shows name, progress and a cancel button while publishing', async () => {
    const onCancel = vi.fn()
    render(<ul><PublicationRow p={pub} cancelling={false} onCancel={onCancel} /></ul>)
    expect(screen.getByText('Movie.mkv')).toBeInTheDocument()
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
    await userEvent.setup().click(screen.getByRole('button', { name: i18n.t('publication.cancelAria', { name: 'Movie.mkv' }) }))
    expect(onCancel).toHaveBeenCalledWith('p1')
  })

  it('falls back to the asset id and hides cancel/progress once done', () => {
    render(<ul><PublicationRow p={{ ...pub, name: '', state: 'remote_verified' }} cancelling={false} onCancel={vi.fn()} /></ul>)
    expect(screen.getByText(pub.assetId)).toBeInTheDocument()
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(screen.queryByRole('button')).toBeNull()
  })
})
