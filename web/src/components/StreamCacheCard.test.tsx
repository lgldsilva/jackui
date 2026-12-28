import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import i18n from '../lib/i18n'
import StreamCacheCard from './StreamCacheCard'

const m = vi.hoisted(() => ({ stats: vi.fn() }))
vi.mock('../api/client', () => ({ streamCacheStats: m.stats, streamCacheClear: vi.fn() }))
vi.mock('./PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn() }) }))
vi.mock('./ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))

const stats = {
  dataDir: '/data', totalSize: 0, maxSize: 0, numActive: 0, entries: [],
  diskFree: 0, diskTotal: 0, evictedCount: 0, evictedBytes: 0,
}
beforeEach(async () => { await i18n.changeLanguage('en') })
afterEach(() => { cleanup(); vi.clearAllMocks() })

it.each([
  [{ expiryBlocked: 'favorites', expiryBlockedBy: 1 }, /1 favorite matches no torrent/],
  [{ expiryBlocked: 'favorites', expiryBlockedBy: 2 }, /2 favorites match no torrent/],
  [{ expiryBlocked: 'downloads_in_cache' }, /no download folder set/],
])('says why the expiry is suspended: %o', async (blocked, text) => {
  m.stats.mockResolvedValue({ ...stats, ...blocked })
  render(<StreamCacheCard />)
  expect(await screen.findByText(text)).toBeInTheDocument()
})

it('says nothing when the expiry is not suspended', async () => {
  m.stats.mockResolvedValue(stats)
  render(<StreamCacheCard />)
  await screen.findByText(/Folder|folder/)
  expect(screen.queryByText(/Expiry suspended/)).toBeNull()
})
