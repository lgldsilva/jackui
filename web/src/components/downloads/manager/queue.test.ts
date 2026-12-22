import { expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import { localRows, torrentName, visibleSelection } from './queue'

it('groups files once, weights progress by size and never selects a newly added sibling', () => {
  const file = { id: 1, infoHash: 'abc', fileSize: 10, bytesDownloaded: 10, status: 'completed', name: 'A' } as DownloadEntry
  const before = localRows([file], new Map())
  const after = localRows([file, { ...file, id: 2, status: 'downloading', fileSize: 90, bytesDownloaded: 0 }], new Map())
  expect(after).toHaveLength(1)
  expect(after[0]).toMatchObject({ progress: 10, size: 100, state: 'downloading' })
  expect(visibleSelection(after, new Set([before[0].id]))).toEqual([])
})

it('keeps unrelated hashless entries apart and clamps progress even after a recheck', () => {
  for (let n=1; n<=40; n++) {
    const files = Array.from({length:n},(_,i)=>({
      id:i+1, name:String(i), infoHash:'', fileSize:n, bytesDownloaded:i*2, status:'downloading',
    } as DownloadEntry))
    const rows = localRows(files, new Map())
    expect(rows).toHaveLength(n)
    expect(rows.every(r => r.progress >= 0 && r.progress <= 100)).toBe(true)
    const ids = new Set(rows.map(r=>r.id))
    expect(ids.size).toBe(n)
    expect(visibleSelection(rows.slice(1),ids)).toEqual(rows.slice(1))
  }
})

it('names the torrent after the live swarm, the common folder for episodes, or the stored name', () => {
  const mk = (name: string, filePath: string, id: number) =>
    ({ id, infoHash: 'abc', name, filePath, fileSize: 10, bytesDownloaded: 1, status: 'downloading' }) as DownloadEntry
  const live = { infoHash: 'abc', name: 'Real Torrent', totalSize: 20 } as TorrentInfo
  // live.name vence qualquer nome armazenado
  expect(torrentName([mk('Ep S01E01.mkv','/dl/Show/S01E01.mkv',1)], live)).toBe('Real Torrent')
  // nome de episódio sem live → pasta comum
  expect(torrentName([
    mk('Show S01E01.mkv','/dl/Show/S01E01.mkv',1),
    mk('Show S01E02.mkv','/dl/Show/S01E02.mkv',2),
  ])).toBe('Show')
  expect(torrentName([
    mk('Episode 1.mkv','Season/Episode 1.mkv',1),
    mk('Episode 2.mkv','Season/Episode 2.mkv',2),
  ])).toBe('Season')
  // episódios sem pasta comum → nome armazenado
  expect(torrentName([
    mk('A S01E01.mkv','/x/A/S01E01.mkv',1),
    mk('B S01E02.mkv','/y/B/S01E02.mkv',2),
  ])).toBe('A S01E01.mkv')
  // nome simples (arquivo único) permanece
  expect(torrentName([mk('Movie','/data/Movie.mkv',3)])).toBe('Movie')
  // filho sem name: cai no filePath (paridade com groupByHash)
  const unnamed = { id: 4, infoHash: 'abc', filePath: '/data/NoName/clip.mkv', fileSize: 10, bytesDownloaded: 1, status: 'downloading' } as DownloadEntry
  expect(torrentName([unnamed])).toBe('/data/NoName/clip.mkv')
  // a fila agrupada usa a mesma regra
  const rows = localRows([
    mk('Episode 1.mkv','Season/Episode 1.mkv',1),
    mk('Episode 2.mkv','Season/Episode 2.mkv',2),
  ], new Map())
  expect(rows).toHaveLength(1)
  expect(rows[0].name).toBe('Season')
})
