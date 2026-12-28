import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../api/client'
import type { Publication, PublicationPack } from '../../api/publication'
import { trackerScope } from '../../lib/trackerScope'
import i18n from '../../lib/i18n'
import { DriveSwarms, DriveTorrentDetails } from '../publication/DriveTorrentDetails'
import { TrackerBar } from './TrackerBar'
import { SeedRisk } from './SeedRisk'

const calls = vi.hoisted(() => ({
  confirm: vi.fn(), downloadStartSeed: vi.fn(), downloadBatchPause: vi.fn(), downloadBatchResume: vi.fn(),
  streamPause: vi.fn(), streamResume: vi.fn(), setPackSeed: vi.fn(), requestPublicationSeed: vi.fn(),
  stopPublicationSeed: vi.fn(), change: vi.fn(), refresh: vi.fn(),
}))
vi.mock('../../api/client', () => calls)
vi.mock('../../api/publication', () => calls)
vi.mock('../ConfirmDialog', () => ({ useConfirm: () => calls.confirm }))
vi.mock('../publication/PublicationContext', () => ({
  usePublication: () => ({ destinations: [{ accountId: 'a', logicalId: 'l', seedNode: 'primary', seedable: true }] }),
}))

const hash = 'b'.repeat(40)
const domain = 'tr.amigos-share.club'
const pub = {
  id: 'p', trackerDomains: [domain], assetId: 'torrent:' + hash + ':0', sourceMode: 'swarm',
  state: 'remote_verified', accountId: 'a', logicalId: 'l', seedRequested: true,
} as Publication
const pack = { ...pub, infoHash: hash, total: 4, archived: 0, seedRequested: 3, folder: 'Pack' } as unknown as PublicationPack
const row = { infoHash: hash, id: 2, name: 'Local', status: 'completed' } as DownloadEntry
const live = { infoHash: hash, status: 'seeding', activePeers: 4, seeders: 3, downRate: 0, upRate: 100,
  trackers: ['https://user:pass@tr.amigos-share.club/secret'] } as TorrentInfo
const drive = { packs: [pack], items: [pub], reload: async () => {} }
const props = { domain, disabled: false, change: calls.change, refresh: calls.refresh }
const click = (action: string) => fireEvent.click(screen.getByRole('button', { name: i18n.t('downloads.page.trackerActions.' + action) }))

beforeEach(() => { vi.resetAllMocks(); calls.confirm.mockResolvedValue(true) })
afterEach(cleanup)

it('stops only the matching group after approval and reports partial failure', async () => {
  const queued = { ...row, id: 12, status: 'queued' as const }
  const scope = trackerScope([row, queued, { ...queued, id: 13, infoHash: 'other' }], [live], drive, domain)
  render(<TrackerBar {...props} scope={scope} />)
  calls.confirm.mockResolvedValueOnce(false)
  click('pause')
  await waitFor(() => expect(calls.confirm).toHaveBeenCalledOnce())
  expect(calls.confirm.mock.calls[0][0].message).toContain('72')
  expect(calls.downloadBatchPause).not.toHaveBeenCalled()
  calls.streamPause.mockRejectedValueOnce(new Error('offline'))
  click('pause')
  await waitFor(() => expect(calls.refresh).toHaveBeenCalledOnce())
  expect(calls.downloadBatchPause).toHaveBeenCalledWith([12])
  expect(calls.streamPause).toHaveBeenCalledWith(hash)
  expect(calls.stopPublicationSeed).toHaveBeenCalledWith('p')
  expect(calls.setPackSeed).toHaveBeenCalledWith(pack, false)
  expect(screen.getByRole('status')).toHaveTextContent('1')
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '' } })
  expect(calls.change).toHaveBeenCalledWith('')
  expect(screen.queryByRole('status')).toBeNull()
})

it('seeds local and Drive copies and displays the independent seed worker', async () => {
  const scope = trackerScope([row], [], { ...drive, items: [{ ...pub, seedRequested: false }] }, domain)
  render(<TrackerBar {...props} scope={scope} />)
  expect(screen.getByText(/primary/)).toBeVisible()
  click('seed')
  await waitFor(() => expect(calls.refresh).toHaveBeenCalledOnce())
  expect(calls.downloadStartSeed).toHaveBeenCalledWith(2)
  expect(calls.requestPublicationSeed).toHaveBeenCalledWith('p')
  expect(calls.setPackSeed).toHaveBeenCalledWith(pack, true)
})

it('resumes the queue and the paused swarm without changing Drive orders', async () => {
  const scope = trackerScope([{ ...row, status: 'paused' }], [{ ...live, status: 'paused' }], drive, domain)
  render(<TrackerBar {...props} scope={scope} />)
  click('resume')
  await waitFor(() => expect(calls.refresh).toHaveBeenCalledOnce())
  expect(calls.downloadBatchResume).toHaveBeenCalledWith([2])
  expect(calls.streamResume).toHaveBeenCalledWith(hash)
  expect(calls.setPackSeed).not.toHaveBeenCalled()
})

it('shows connected peers without credentials and keeps tracker credit unknown', () => {
  const scope = trackerScope([row], [live], drive, domain)
  const { container } = render(<DriveSwarms.Provider value={new Map([[hash, live]])}>
    <SeedRisk scope={scope} /><DriveTorrentDetails hash={hash} domains={[domain]} />
    <TrackerBar {...props} scope={scope} disabled />
  </DriveSwarms.Provider>)
  expect(container).toHaveTextContent('3 seeds · 1 leechers')
  expect(container).toHaveTextContent(i18n.t('downloads.page.hrUnknown'))
  expect(container).not.toHaveTextContent('secret')
  expect(screen.queryByRole('button')).toBeNull()
})

import { GoalContext } from '../../lib/seedGoals'

it('checks only Drive targets when a live-only hash shares the tracker', async () => {
  const warning = vi.fn(async () => '31 h')
  calls.confirm.mockResolvedValueOnce(false)
  const only = { ...live, infoHash: 'a'.repeat(40) }
  const scope = trackerScope([], [only], drive, domain)
  render(<GoalContext.Provider value={{ warning } as never}><TrackerBar {...props} scope={scope} /></GoalContext.Provider>)
  click('pause')
  await waitFor(() => expect(calls.confirm.mock.calls[0]?.[0].message).toContain('31 h'))
  expect(warning.mock.calls[0]).toEqual([[expect.objectContaining({ infoHash: hash }), expect.objectContaining({ infoHash: hash })]])
  expect(calls.setPackSeed).not.toHaveBeenCalled()
  expect(calls.stopPublicationSeed).not.toHaveBeenCalled()
})

it('retains ownership when a completed file pauses its shared live stream', async () => {
  const warning = vi.fn(async () => 'unknown')
  calls.confirm.mockResolvedValueOnce(false)
  const foreign = { ...row, userId: 15 }
  const scope = trackerScope([foreign], [live], { ...drive, packs: [], items: [] }, domain)
  render(<GoalContext.Provider value={{ warning } as never}><TrackerBar {...props} scope={scope} /></GoalContext.Provider>)
  click('pause')
  await waitFor(() => expect(warning).toHaveBeenCalledWith([foreign]))
  expect(calls.streamPause).not.toHaveBeenCalled()
})

it('keeps live-only tracker pause disabled', () => {
  const scope = trackerScope([], [live], { ...drive, items: [], packs: [] }, domain)
  render(<TrackerBar {...props} scope={scope} />)
  expect(screen.getByRole('button', { name: i18n.t('downloads.page.trackerActions.pause') })).toBeDisabled()
})

it('without a guard, ignores completed rows with no pause command', async () => {
  const queued = { ...row, status: 'queued' as const, id: 3, bytesDownloaded: 0, magnet: `magnet:?tr=https://${domain}/announce` }
  const scope = trackerScope([row, queued], [], { ...drive, items: [], packs: [] }, domain)
  render(<TrackerBar {...props} scope={scope} />)
  click('pause')
  await waitFor(() => expect(calls.downloadBatchPause).toHaveBeenCalledWith([3]))
  expect(calls.confirm.mock.calls[0][0].message).not.toContain('72')
})

it.each(['en-US', 'pt-BR'])('has both swarm labels in %s', async language => {
  await i18n.loadLanguages(language)
  for (const key of ['swarmUnknown', 'originalTrackers']) {
    expect(i18n.exists(`downloads.page.${key}`, { lng: language })).toBe(true)
  }
})
