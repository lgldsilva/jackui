import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import { Details } from './Details'
import type { Content, Row } from './queue'

vi.mock('../ActiveTab', () => ({ ActiveTab: () => <div>stream</div> }))
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList: () => null }))
vi.mock('../DownloadCard', () => ({
  DownloadCard: ({ d, live }: { d: DownloadEntry; live?: TorrentInfo }) =>
    <div>{d.status} files={live?.files?.length ?? 0}</div>,
}))

afterEach(cleanup)

function show(files: DownloadEntry[]) {
  const live = { infoHash: 'abc', files: [{}, {}] } as TorrentInfo
  const row = { files, live, hash: 'abc' } as Row
  const content = {
    activeTab: 'all', tabTorrents: {}, tabDownloads: {}, torrentsLoaded: true,
    drive: { items: [], packs: [] }, selected: new Set(), openLocalFor: vi.fn(),
  } as unknown as Content
  render(<Details row={row} content={content} panel="files" open={vi.fn()} close={vi.fn()}/>)
}

const completed = { id: 1, infoHash: 'abc', status: 'completed', fileIndex: -2 } as DownloadEntry

it('keeps whole-torrent file metadata without duplicating the stream', () => {
  show([completed])
  expect(screen.queryByText('stream')).toBeNull()
  expect(screen.getByText('completed files=2')).toBeTruthy()
})

it('keeps moving files visible alongside completed siblings', () => {
  show([{ ...completed, fileIndex: 0 }, { ...completed, id: 2, fileIndex: 1, status: 'moving' }])
  expect(screen.getByText(/^moving files=/)).toBeTruthy()
  expect(screen.getByText(/^completed files=/)).toBeTruthy()
})
