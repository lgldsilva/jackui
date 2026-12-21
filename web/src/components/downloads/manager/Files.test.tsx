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
  const live = { infoHash: 'abc', files: [0, 1].map(index => ({ index, path: 'Season/' + index, size: 100, progress: 0.5, downloaded: 50, isVideo: true, priority: 'normal' })) } as TorrentInfo
  const row = { id: 'local:1:-2', files, live, hash: 'abc' } as Row // real id: swarm gates match on it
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

it('lists all local siblings immediately without expanding a second card', () => {
  show([0, 1].map(fileIndex => ({
    ...completed, id: fileIndex + 1, fileIndex, name: 'Pack', filePath: 'Pack/' + fileIndex,
  })))
  expect(screen.getAllByText('completed files=2')).toHaveLength(2)
})

it('shows the live file list for a whole torrent', () => {
  show([completed])
  expect(screen.getByText('Season/1')).toBeTruthy()
})

it('never adds unselected swarm files to a partial download', () => {
  show([{ ...completed, fileIndex: 0 }])
  expect(screen.queryByText('Season/1')).toBeNull()
})
