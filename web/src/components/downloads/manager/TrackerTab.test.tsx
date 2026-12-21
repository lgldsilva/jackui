import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { streamTrackers } from '../../../api/stream-health'
import { TrackerTab } from './TrackerTab'

vi.mock('../../../api/stream-health', () => ({ streamTrackers: vi.fn() }))
const scrape = vi.mocked(streamTrackers)

afterEach(() => { cleanup(); vi.resetAllMocks() })

it('scrapes trackers through the authorized endpoint and shows masked hosts', async () => {
  scrape.mockResolvedValue([
    { tracker: 'https://tracker.example/announce?key=SECRET', seeders: 7, leechers: 2, ok: true },
    { tracker: 'udp://other.example:6969/announce', seeders: 0, leechers: 0, ok: false },
  ])
  render(<TrackerTab hash="abc" fallbackHosts={[]}/>)
  await waitFor(() => expect(screen.getByText('tracker.example')).toBeVisible())
  expect(screen.getByText('other.example')).toBeVisible()
  expect(document.querySelector('.dm-detail-body, body')!.textContent).not.toContain('SECRET')
  expect(scrape).toHaveBeenCalledWith('abc')
})

it('falls back to masked torrent domains when the scrape is empty or fails', async () => {
  scrape.mockResolvedValue([])
  render(<TrackerTab hash="abc" fallbackHosts={['a.test', 'b.test']}/>)
  await waitFor(() => expect(screen.getByText(/a\.test/)).toBeVisible())
  expect(screen.getByText(/b\.test/)).toBeVisible()
  scrape.mockRejectedValue(new Error('down'))
  cleanup()
  render(<TrackerTab hash="abc" fallbackHosts={['c.test']}/>)
  await waitFor(() => expect(screen.getByText(/c\.test/)).toBeVisible())
})

it('shows a dash when nothing is known about the torrent', async () => {
  scrape.mockResolvedValue([])
  render(<TrackerTab hash="abc" fallbackHosts={[]}/>)
  await waitFor(() => expect(screen.getByText('—')).toBeVisible())
})

it('displays seed and leech counts per tracker', async () => {
  scrape.mockResolvedValue([{ tracker: 'https://t.example/ann', seeders: 4, leechers: 1, ok: true }])
  render(<TrackerTab hash="h" fallbackHosts={[]}/>)
  await waitFor(() => expect(screen.getByText(/4/)).toBeVisible())
})
