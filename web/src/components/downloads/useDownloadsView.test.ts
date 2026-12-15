import { describe, it, expect } from 'vitest'
import { renderHook } from '@testing-library/react'
import { useDownloadsView } from './useDownloadsView'
import type { DownloadEntry, TorrentInfo } from '../../api/client'

const dl = (over: Partial<DownloadEntry> & { id: number }): DownloadEntry => ({
  status: 'downloading',
  infoHash: 'hash',
  fileIndex: 0,
  name: 'x',
  filePath: '',
  fileSize: 1000,
  bytesDownloaded: 0,
  progress: 0,
  magnet: '',
  createdAt: '',
  userId: 1,
  ...over,
} as DownloadEntry)

const torrent = (over: Partial<TorrentInfo> & { infoHash: string }): TorrentInfo => ({
  name: 't',
  status: 'downloading',
  progress: 0,
  downRate: 0,
  upRate: 0,
  peers: 0,
  ...over,
} as TorrentInfo)

const defaultParams = {
  items: [] as DownloadEntry[],
  torrents: [] as TorrentInfo[],
  sortCol: 'created_at',
  sortDir: 'desc',
  maxActive: 0,
  activeTab: 'downloading' as const,
  completedFilter: 'all' as const,
}

describe('useDownloadsView', () => {
  it('downloading tab contains only downloading + queued, never paused/failed', () => {
    const items = [
      dl({ id: 1, status: 'downloading' }),
      dl({ id: 2, status: 'queued' }),
      dl({ id: 3, status: 'paused' }),
      dl({ id: 4, status: 'failed' }),
    ]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items }))
    expect(result.current.tabDownloads.downloading.map(d => d.id)).toEqual([1, 2])
    expect(result.current.tabDownloads.paused.map(d => d.id)).toEqual([3])
    expect(result.current.tabDownloads.failed.map(d => d.id)).toEqual([4])
  })

  it('hides Drive seed rows and their live torrent', () => {
    const items = [dl({ id: 1, status: 'completed', infoHash: 'a' }), dl({ id: 2, status: 'completed', infoHash: 'd', keepSeeding: true })]
    const torrents = [torrent({ infoHash: 'd', status: 'seeding' })]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, torrents, activeTab: 'completed' }))
    expect(result.current.tabDownloads.all.map(d => d.id)).toEqual([1])
    expect(result.current.completedDownloads.map(d => d.id)).toEqual([1])
    expect(result.current.tabTorrents.completed).toEqual([])
    expect(result.current.tabCounts.completed).toBe(1)
    expect(result.current.tabCounts.all).toBe(1)
  })

  it('hides seed rows of any user outside the all-users view (or with auth off)', () => {
    const items = [dl({ id: 1, status: 'completed', keepSeeding: true }), dl({ id: 2, status: 'completed', userId: 9, keepSeeding: true })]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, activeTab: 'completed' }))
    expect(result.current.tabDownloads.all).toEqual([])
  })

  it('keeps another user’s Drive seed rows (admin all-users view)', () => {
    const items = [dl({ id: 1, status: 'completed', keepSeeding: true }), dl({ id: 2, status: 'completed', userId: 9, keepSeeding: true })]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, activeTab: 'completed', allUsersViewerId: 1 }))
    expect(result.current.tabDownloads.all.map(d => d.id)).toEqual([2])
  })

  it('paused streaming torrents show up in the paused tab, not downloading', () => {
    const torrents = [
      torrent({ infoHash: 'a', status: 'downloading' }),
      torrent({ infoHash: 'b', status: 'paused' }),
      torrent({ infoHash: 'c', status: 'complete' }),
    ]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, torrents }))
    expect(result.current.tabTorrents.downloading.map(t => t.infoHash)).toEqual(['a'])
    expect(result.current.tabTorrents.paused.map(t => t.infoHash)).toEqual(['b'])
    expect(result.current.tabTorrents.completed.map(t => t.infoHash)).toEqual(['c'])
    expect(result.current.tabCounts.downloading).toBe(1)
    expect(result.current.tabCounts.paused).toBe(1)
    expect(result.current.tabCounts.completed).toBe(1)
  })

  it('displayTorrents omite torrentes que possuem DownloadEntry', () => {
    const items = [dl({ id: 1, infoHash: 'a' })]
    const torrents = [
      torrent({ infoHash: 'a' }),
      torrent({ infoHash: 'b' }),
    ]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, torrents }))
    expect(result.current.tabTorrents.all.map(t => t.infoHash)).toEqual(['b'])
  })

  it('tabCounts.paused soma streaming paused + downloads paused', () => {
    const items = [
      dl({ id: 1, infoHash: 'a', status: 'paused' }),
      dl({ id: 2, infoHash: 'a', status: 'paused' }),
      dl({ id: 3, infoHash: 'b', status: 'paused' }),
    ]
    const torrents = [torrent({ infoHash: 'c', status: 'paused' })]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, torrents }))
    // 2 torrents pausados em background (a e b) + 1 streaming pausado (c)
    expect(result.current.tabCounts.paused).toBe(3)
  })

  it('lists archived rows only under archived; every other tab and count leaves them out', () => {
    const at = '2026-12-01T00:00:00Z'
    const items = [
      dl({ id: 1, infoHash: 'a', status: 'downloading' }),
      dl({ id: 2, infoHash: 'b', status: 'downloading', archivedAt: at }),
      dl({ id: 3, infoHash: 'c', status: 'completed', archivedAt: at }),
      dl({ id: 4, infoHash: 'c', status: 'completed', archivedAt: at, fileIndex: 1 }),
      dl({ id: 5, infoHash: 'd', status: 'paused', archivedAt: null }),
    ]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, activeTab: 'archived' }))
    const v = result.current
    expect(v.tabDownloads.archived.map(d => d.id).sort()).toEqual([2, 3, 4])
    expect(v.tabDownloads.all.map(d => d.id).sort()).toEqual([1, 5])
    expect(v.tabDownloads.downloading.map(d => d.id)).toEqual([1])
    expect(v.tabDownloads.completed).toEqual([])
    expect(v.tabCounts).toMatchObject({ all: 2, downloading: 1, paused: 1, completed: 0, archived: 2 })
    expect(v.tabTorrents.archived).toEqual([])
    expect(v.stalledCount).toBe(1)
    expect(v.hasCompletedForTab).toBe(false)
  })

  it('an archived row keeps its live torrent off the streaming cards', () => {
    const items = [dl({ id: 1, infoHash: 'a', status: 'completed', archivedAt: '2026-12-01T00:00:00Z' })]
    const torrents = [torrent({ infoHash: 'a', status: 'seeding' })]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items, torrents }))
    expect(result.current.tabTorrents.all).toEqual([])
    expect(result.current.tabCounts.all).toBe(0)
  })

  it('stalledCount considera downRate === 0 e bytesDownloaded < fileSize', () => {
    const items = [
      dl({ id: 1, status: 'downloading', downRate: 0, bytesDownloaded: 100, fileSize: 1000 }),
      dl({ id: 2, status: 'downloading', downRate: 100, bytesDownloaded: 100, fileSize: 1000 }),
      dl({ id: 3, status: 'downloading', downRate: 0, bytesDownloaded: 1000, fileSize: 1000 }),
    ]
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, items }))
    expect(result.current.stalledCount).toBe(1)
  })

  it('does not list the data-less torrent a Drive card stands for', () => {
    const torrents = [torrent({ infoHash: 'a'.repeat(40) }), torrent({ infoHash: 'b'.repeat(40) })]
    const driveHashes = new Set(['a'.repeat(40)])
    const { result } = renderHook(() => useDownloadsView({ ...defaultParams, torrents, driveHashes }))
    expect(result.current.tabTorrents.downloading.map(t => t.infoHash)).toEqual(['b'.repeat(40)])
    expect(result.current.tabCounts.downloading).toBe(1)
  })
})
