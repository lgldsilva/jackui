import { expect, it } from 'vitest'
import type { DownloadEntry } from '../../../api/client'
import { localRows, visibleSelection } from './queue'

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
