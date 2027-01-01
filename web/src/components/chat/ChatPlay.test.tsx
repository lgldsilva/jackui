import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchResult, StreamFile } from '../../api/client'
import type { ChatDownload } from './types'

const m = vi.hoisted(() => ({ play: vi.fn(), resolve: vi.fn() }))
vi.mock('../PlayerProvider', () => ({ usePlayer: () => ({ playSingle: m.play }) }))
vi.mock('../files/resolveTorrentFiles', () => ({ resolveTorrentFiles: (...a: unknown[]) => m.resolve(...a) }))
vi.mock('../TorrentContentsModal', () => ({
  default: ({ onPlayFile, result }: { onPlayFile: (r: SearchResult, i: number) => void; result: SearchResult }) => (
    <button type="button" onClick={() => onPlayFile(result, 5)}>choose 5</button>
  ),
}))

import ChatPlay from './ChatPlay'

const video = (index: number, path: string): StreamFile => ({ index, path, size: 1, isVideo: true } as StreamFile)
const extra = (index: number, path: string): StreamFile => ({ index, path, size: 1, isVideo: false } as StreamFile)
const target = (title: string, intent: Partial<ChatDownload['intent']>): ChatDownload => ({
  result: { title, infoHash: 'a'.repeat(40), magnetUri: 'magnet:?xt=urn:btih:' + 'a'.repeat(40) } as SearchResult,
  intent: {
    action: 'search', title: 'Ruptura', aliases: ['Severance'], year: 0, kind: 'tv', season: 2, episode: 3,
    resolution: '', audio: '', suggestions: [], ...intent,
  },
})
const pack = [1, 2, 3, 4].map(n => video(n + 4, `Severance.S02/Severance.S02E0${n}.1080p.mkv`))

const open = async (files: StreamFile[] | null, wanted: ChatDownload, error = '') => {
  m.resolve.mockResolvedValue({ files, error, cancelled: false })
  const onClose = vi.fn()
  await act(async () => { render(<ChatPlay target={wanted} onClose={onClose} />) })
  return onClose
}

describe('ChatPlay', () => {
  beforeEach(() => { m.play.mockReset(); m.resolve.mockReset() })
  afterEach(cleanup)

  it('opens the requested episode of a season pack', async () => {
    const wanted = target('Severance.S02.1080p', {})
    const onClose = await open([extra(0, 'Severance.S02/info.nfo'), ...pack], wanted)
    expect(m.play.mock.calls).toEqual([[wanted.result, 7]])
    expect(onClose).toHaveBeenCalledOnce()
  })

  const film = { title: 'Duna', aliases: ['Dune'], kind: 'movie' as const, season: 0, episode: 0, year: 2021 }

  it('opens the film and not its sample', async () => {
    const wanted = target('Duna.2021.1080p', film)
    await open([extra(0, 'Dune/poster.jpg'), video(1, 'Dune/Sample/Dune.2021.sample.mkv'), video(2, 'Dune/Dune.2021.1080p.mkv')], wanted)
    expect(m.play.mock.calls).toEqual([[wanted.result, 2]])
  })

  it.each([
    ['another episode', {}, 'Severance.S02E04.1080p.mkv'],
    ['a sample', film, 'Dune.2021/Sample/Dune.2021.sample.mkv'],
    ['a result that may be another title', { ...film, doubtful: true }, 'Dune.2021.1080p.mkv'],
  ])('does not play the only video by itself when it is %s', async (_, intent, path) => {
    await open([video(0, path)], target(path, intent))
    expect(m.play).not.toHaveBeenCalled()
    expect(screen.getByText('choose 5')).toBeInTheDocument()
  })

  it.each([
    ['a whole season', { episode: 0 }],
    ['an episode that is not there', { episode: 8 }],
  ])('asks which file to open for %s', async (_, intent) => {
    const wanted = target('Severance.S02.1080p', intent)
    await open(pack, wanted)
    expect(m.play).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('choose 5'))
    expect(m.play.mock.calls).toEqual([[wanted.result, 5]])
  })

  it('says that the list did not come and tries again', async () => {
    const wanted = target('Severance.S02.1080p', {})
    await open(null, wanted, 'no peers')
    expect(screen.getByRole('alert').textContent).toContain('no peers')
    m.resolve.mockResolvedValue({ files: pack, error: '', cancelled: false })
    await act(async () => { fireEvent.click(screen.getByRole('alert').querySelector('button')!) })
    expect(m.play.mock.calls).toEqual([[wanted.result, 7]])
  })

  it('does not start playing after it was closed', async () => {
    let answer = (_: unknown) => {}
    m.resolve.mockReturnValue(new Promise(r => { answer = r }))
    const view = render(<ChatPlay target={target('Severance.S02.1080p', {})} onClose={vi.fn()} />)
    view.unmount()
    await act(async () => { answer({ files: pack, error: '', cancelled: false }) })
    expect(m.play).not.toHaveBeenCalled()
  })
})
