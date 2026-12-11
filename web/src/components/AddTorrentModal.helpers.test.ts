import { vi, describe, it, expect, beforeEach } from 'vitest'

const downloadCreate = vi.fn()
const downloadBatchCreate = vi.fn()
const downloadTorrent = vi.fn()

// Keep pure helpers (createParamsWhenFilesUnknown, sentinels) real so a
// regression to fileIndex:0 fails this suite — only stub the network layer.
vi.mock('../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    downloadCreate: (...a: unknown[]) => downloadCreate(...a),
    downloadBatchCreate: (...a: unknown[]) => downloadBatchCreate(...a),
    downloadTorrent: (...a: unknown[]) => downloadTorrent(...a),
  }
})

import {
  confirmDownloads, planDriveItems, drivePlanMessage, submitItemsToDrive, batchFailureMessage, singleAddedResult,
  type TFn, type TorrentItem,
} from './AddTorrentModal.helpers'
import { AUTO_FILE_INDEX, WHOLE_TORRENT_FILE_INDEX } from '../api/downloads'
import { MAX_DIRECT_FILES } from '../lib/driveDirect'
import i18n from '../lib/i18n'

const INTERNAL_ID = '__internal__'
// A canonical v1 info hash: the Drive plan refuses anything it cannot resolve.
const HASH = 'a'.repeat(40)

// The default-selection heuristic is irrelevant here: every test sets the
// selection explicitly.
function f(index: number) {
  return { index, path: `f${index}.mkv`, size: 10, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' as const }
}

function item(over: Partial<TorrentItem> & Pick<TorrentItem, 'id' | 'name'>): TorrentItem {
  return {
    loading: false,
    selectedFiles: new Set(),
    infoHash: HASH,
    magnet: `magnet:?xt=urn:btih:${HASH}`,
    ...over,
  }
}

describe('confirmDownloads — unresolved file list', () => {
  beforeEach(() => {
    downloadCreate.mockReset().mockResolvedValue({ id: 1 })
    downloadBatchCreate.mockReset()
    downloadTorrent.mockReset()
  })

  // Regression: without a resolved file list we used fileIndex:0 → only .nfo.
  it('enqueues AUTO_FILE_INDEX (-1) when item has no files', async () => {
    const n = await confirmDownloads(
      [item({ id: '1', name: 'Scene.Pack.mp4', files: undefined })],
      INTERNAL_ID,
      '',
    )
    expect(n).toBe(1)
    expect(downloadCreate).toHaveBeenCalledTimes(1)
    const payload = downloadCreate.mock.calls[0][0] as { fileIndex: number }
    expect(payload.fileIndex).toBe(AUTO_FILE_INDEX)
    expect(payload.fileIndex).toBe(-1)
    expect(payload.fileIndex).not.toBe(0)
    expect(downloadBatchCreate).not.toHaveBeenCalled()
  })

  it('enqueues AUTO_FILE_INDEX when files is empty array', async () => {
    await confirmDownloads(
      [item({ id: '1', name: 'Empty', files: [] })],
      INTERNAL_ID,
      '',
    )
    const payload = downloadCreate.mock.calls[0][0] as { fileIndex: number }
    expect(payload.fileIndex).toBe(AUTO_FILE_INDEX)
    expect(payload.fileIndex).not.toBe(0)
  })

  it('uses whole-torrent sentinel when every file is selected', async () => {
    const files = [
      { index: 0, path: 'a.nfo', size: 34, isVideo: false, downloaded: 0, progress: 0, priority: 'normal' as const },
      { index: 1, path: 'b.mp4', size: 1e9, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' as const },
    ]
    await confirmDownloads(
      [item({
        id: '1',
        name: 'Pack',
        files,
        selectedFiles: new Set([0, 1]),
      })],
      INTERNAL_ID,
      '',
    )
    expect(downloadCreate).toHaveBeenCalledWith(
      expect.objectContaining({ fileIndex: WHOLE_TORRENT_FILE_INDEX }),
    )
  })
})

describe('confirmDownloads — destination', () => {
  beforeEach(() => {
    downloadCreate.mockReset().mockResolvedValue({ id: 1 })
    downloadBatchCreate.mockReset()
    downloadTorrent.mockReset()
  })

  it('passes the homelab folder to the whole-torrent row', async () => {
    const files = [f(0), f(1)]
    await confirmDownloads(
      [item({ id: '1', name: 'Pack', files, selectedFiles: new Set([0, 1]) })],
      INTERNAL_ID,
      '',
      { destBase: '/mnt/media', destSubdir: 'movies' },
    )
    expect(downloadCreate).toHaveBeenCalledWith(
      expect.objectContaining({ fileIndex: WHOLE_TORRENT_FILE_INDEX, destBase: '/mnt/media', destSubdir: 'movies' }),
    )
  })

  it('passes the homelab folder to the batch of picked files', async () => {
    const files = [f(0), f(1)]
    await confirmDownloads(
      [item({ id: '1', name: 'Pack', files, selectedFiles: new Set([1]) })],
      INTERNAL_ID,
      '',
      { destBase: '/mnt/media', destSubdir: '' },
    )
    expect(downloadBatchCreate).toHaveBeenCalledWith(
      expect.objectContaining({ destBase: '/mnt/media', destSubdir: undefined }),
    )
  })

  it('passes the homelab folder when the file list is unknown', async () => {
    await confirmDownloads(
      [item({ id: '1', name: 'Pack', files: undefined })],
      INTERNAL_ID,
      '',
      { destBase: '/mnt/media', destSubdir: 'movies' },
    )
    expect(downloadCreate).toHaveBeenCalledWith(
      expect.objectContaining({ fileIndex: AUTO_FILE_INDEX, destBase: '/mnt/media', destSubdir: 'movies' }),
    )
  })
})

describe('planDriveItems', () => {
  it('counts the selected files across every torrent', () => {
    const items = [
      item({ id: '1', name: 'A', files: [f(0), f(1)], selectedFiles: new Set([0]) }),
      item({ id: '2', name: 'B', files: [f(0), f(1), f(2)], selectedFiles: new Set([1, 2]) }),
    ]
    expect(planDriveItems(items)).toEqual({ ok: true, total: 3 })
  })

  it('refuses a torrent whose file list is not known yet', () => {
    expect(planDriveItems([item({ id: '1', name: 'Pack', files: undefined })])).toEqual(
      { ok: false, reason: 'noFiles', name: 'Pack' },
    )
  })

  it('names the torrent with nothing selected', () => {
    expect(planDriveItems([item({ id: '1', name: 'Pack', files: [f(0)], selectedFiles: new Set() })])).toEqual(
      { ok: false, reason: 'empty', name: 'Pack' },
    )
  })

  it('accepts two season packs that together reach the cap', () => {
    const files = Array.from({ length: MAX_DIRECT_FILES / 2 }, (_, i) => f(i))
    const items = [
      item({ id: '1', name: 'S01', files, selectedFiles: new Set(files.map(x => x.index)) }),
      item({ id: '2', name: 'S02', files, selectedFiles: new Set(files.map(x => x.index)) }),
    ]
    expect(planDriveItems(items)).toEqual({ ok: true, total: MAX_DIRECT_FILES })
  })

  it('refuses a request above the cap even when each torrent is under it', () => {
    const files = Array.from({ length: MAX_DIRECT_FILES / 2 + 1 }, (_, i) => f(i))
    const items = [
      item({ id: '1', name: 'A', files, selectedFiles: new Set(files.map(x => x.index)) }),
      item({ id: '2', name: 'B', files, selectedFiles: new Set(files.map(x => x.index)) }),
    ]
    expect(planDriveItems(items)).toEqual({ ok: false, reason: 'tooMany', max: MAX_DIRECT_FILES })
  })

  it('refuses a torrent with no source, before any POST', () => {
    const bare = { ...item({ id: '1', name: 'Pack', files: [f(0)], selectedFiles: new Set([0]) }), infoHash: '', magnet: '' }
    expect(planDriveItems([bare])).toEqual({ ok: false, reason: 'noSource', name: 'Pack' })
  })

  it('refuses a hash with no canonical form and no magnet', () => {
    const base32 = { ...item({ id: '1', name: 'Pack', files: [f(0)], selectedFiles: new Set([0]) }), infoHash: 'MFRGGZDFMZTWQ2LK', magnet: '' }
    expect(planDriveItems([base32])).toEqual({ ok: false, reason: 'noSource', name: 'Pack' })
  })

  it('accepts a magnet-only torrent with a valid btih', () => {
    const magnetOnly = {
      ...item({ id: '1', name: 'Pack', files: [f(0)], selectedFiles: new Set([0]) }),
      infoHash: undefined,
      magnet: `magnet:?xt=urn:btih:${HASH}&tr=https%3A%2F%2Ftracker.example%2Fannounce`,
    }
    expect(planDriveItems([magnetOnly])).toEqual({ ok: true, total: 1 })
  })
})

describe('singleAddedResult', () => {
  it('hands over the one queued torrent', () => {
    const out = singleAddedResult([item({ id: '1', name: 'A' })])
    expect(out).toEqual(expect.objectContaining({ title: 'A', infoHash: HASH, magnetUri: `magnet:?xt=urn:btih:${HASH}` }))
  })

  it('hands over nothing for a batch', () => {
    expect(singleAddedResult([item({ id: '1', name: 'A' }), item({ id: '2', name: 'B' })])).toBeNull()
    expect(singleAddedResult([])).toBeNull()
  })
})

describe('drivePlanMessage', () => {
  const t = i18n.t.bind(i18n) as TFn

  it('names the torrent a per-item failure refers to', () => {
    expect(drivePlanMessage(t, { ok: false, reason: 'empty', name: 'Pack' })).toBe(
      i18n.t('downloads.addTorrent.driveItemInvalid', { name: 'Pack', reason: i18n.t('publication.direct.validation.empty') }),
    )
  })

  it('reports the aggregate cap without a torrent name', () => {
    expect(drivePlanMessage(t, { ok: false, reason: 'tooMany', max: 10 })).toBe(
      i18n.t('publication.direct.validation.tooMany', { max: 10 }),
    )
  })

  it('maps a missing source to its own explanation', () => {
    expect(drivePlanMessage(t, { ok: false, reason: 'noSource', name: 'Pack' })).toBe(
      i18n.t('downloads.addTorrent.driveItemInvalid', {
        name: 'Pack', reason: i18n.t('downloads.addTorrent.driveNoSource'),
      }),
    )
  })
})

describe('submitItemsToDrive', () => {
  const dest = { accountId: 'me@example.com', logicalId: 'library' }
  const hash = 'e'.repeat(40)

  it('publishes every torrent and adds the outcomes up', async () => {
    const submit = vi.fn()
      .mockResolvedValueOnce({ created: 2, failed: 0 })
      .mockResolvedValueOnce({ created: 0, failed: 1, reason: 'boom' })
    const items = [
      { ...item({ id: '1', name: 'A' }), magnet: undefined, infoHash: hash, files: [f(0), f(1)], selectedFiles: new Set([0, 1]) },
      item({ id: '2', name: 'B', files: [f(0)], selectedFiles: new Set([0]) }),
    ]

    const out = await submitItemsToDrive(submit, items, dest, { seed: true, node: 'arm' })

    expect(out).toEqual({ created: 2, failed: 1, total: 3, firstName: 'B', reason: 'boom' })
    expect(submit).toHaveBeenNthCalledWith(1, expect.objectContaining({
      // No magnet on an uploaded .torrent: the info hash is the source.
      result: expect.objectContaining({ magnetUri: `magnet:?xt=urn:btih:${hash}`, infoHash: hash }),
      dest,
      seed: true,
      node: 'arm',
    }))
    expect(submit).toHaveBeenNthCalledWith(2, expect.objectContaining({
      result: expect.objectContaining({ magnetUri: `magnet:?xt=urn:btih:${HASH}` }),
    }))
  })

  it('reports progress across every torrent of the batch', async () => {
    const submit = vi.fn(async (input: { onProgress?: (done: number, total: number) => void; selected: ReadonlySet<number> }) => {
      const n = input.selected.size
      for (let i = 1; i <= n; i++) input.onProgress?.(i, n)
      return { created: n, failed: 0 }
    })
    const items = [
      item({ id: '1', name: 'S01', files: [f(0), f(1), f(2)], selectedFiles: new Set([0, 1]) }),
      item({ id: '2', name: 'S02', files: [f(0), f(1)], selectedFiles: new Set([0, 1]) }),
    ]
    const seen: [number, number][] = []
    await submitItemsToDrive(submit, items, dest, { onProgress: (done, total) => seen.push([done, total]) })
    expect(seen).toEqual([[1, 4], [2, 4], [3, 4], [4, 4]])
  })

  it('passes no progress callback when none was asked', async () => {
    const submit = vi.fn().mockResolvedValue({ created: 1, failed: 0 })
    await submitItemsToDrive(submit, [item({ id: '1', name: 'A', files: [f(0)], selectedFiles: new Set([0]) })], dest)
    expect(submit.mock.calls[0][0]).not.toHaveProperty('onProgress')
  })

  it('keeps the first failing torrent when several fail', async () => {
    const submit = vi.fn()
      .mockResolvedValueOnce({ created: 0, failed: 1, reason: 'first' })
      .mockResolvedValueOnce({ created: 0, failed: 2, reason: 'second' })
    const out = await submitItemsToDrive(submit, [item({ id: '1', name: 'A' }), item({ id: '2', name: 'B' })], dest)
    expect(out).toEqual({ created: 0, failed: 3, total: 3, firstName: 'A', reason: 'first' })
  })
})

describe('batchFailureMessage', () => {
  const t = i18n.t.bind(i18n) as TFn

  it('counts the whole batch and names the torrent behind the first failure', () => {
    expect(batchFailureMessage(t, { created: 1, failed: 1, total: 2, firstName: 'B', reason: 'already published' })).toBe(
      i18n.t('publication.direct.partialFailed', {
        failed: 1,
        total: 2,
        reason: i18n.t('downloads.addTorrent.driveItemInvalid', { name: 'B', reason: 'already published' }),
      }),
    )
  })

  it('uses the all-failed wording when nothing was created', () => {
    expect(batchFailureMessage(t, { created: 0, failed: 3, total: 3, firstName: 'A', reason: 'read only' })).toBe(
      i18n.t('publication.direct.allFailed', {
        reason: i18n.t('downloads.addTorrent.driveItemInvalid', { name: 'A', reason: 'read only' }),
      }),
    )
  })
})
