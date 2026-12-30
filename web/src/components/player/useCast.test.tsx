import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { TorrentInfo } from '../../api/client'
import type { CastDevice, CastSession } from '../../api/cast'
import i18n from '../../lib/i18n'
import { CastBar } from './CastBar'
import { CastMenu } from './CastMenu'
import { castSubtitle, type SubtitleChoice } from './castSubtitle'
import { useResumePlayback } from './useResumePlayback'
import { useCast } from './useCast'
import { useState } from 'react'

const m = vi.hoisted(() => ({ library: vi.fn(), devices: vi.fn(), start: vi.fn(), get: vi.fn(), command: vi.fn(), stop: vi.fn(), resume: vi.fn() }))
vi.mock('../../api/cast', () => ({ castDevices: m.devices, castStart: m.start, castGet: m.get, castCommand: m.command, castStop: m.stop }))
vi.mock('../../api/client', async original => ({ ...await original<object>(), libraryUpdateResume: m.resume, libraryGetByHash: m.library }))

const HASH = 'a'.repeat(40)
const info = {
  infoHash: HASH.toUpperCase(), name: 'Show', totalSize: 1, peers: 1, seeders: 1, downRate: 0, upRate: 0, progress: 1, primaryFile: 0,
  files: [{ index: 0, path: 'a.mkv', isVideo: true }, { index: 1, path: 'b.mkv', isVideo: true }, { index: 2, path: 'c.txt', isVideo: false }],
} as unknown as TorrentInfo
const noSub: SubtitleChoice = { subActive: null, sidecarIdx: null, embeddedSub: null, customSubURL: null, sidecars: [] }
const session = (over: Partial<CastSession> = {}): CastSession => ({ id: 's1', deviceId: 1, device: 'Sala', infoHash: HASH, fileIndex: 0, title: 'a', state: 'playing', position: 100, duration: 1000, ...over })
const sala = (over: Partial<CastDevice> = {}): CastDevice => ({ id: 1, name: 'Sala', busy: false, ...over })
const mine = (over: Partial<CastSession> = {}) => sala({ busy: true, session: session(over), mine: true })

let video: HTMLVideoElement
const started = vi.fn()
const returned = vi.fn()
let paused: ReturnType<typeof vi.fn>
let positionRef: ReturnType<typeof useCast>['positionRef']

type Args = Partial<Parameters<typeof useCast>[0]>
function Harness(over: Args) {
  const cast = useCast({ info, selectedFile: 0, videoRef: { current: video }, libraryEntryID: 9, privatePlayback: false, audioMode: false, subtitle: noSub, getPlayhead: () => 0, resumePosition: null, onStart: started, onReturn: returned, ...over })
  positionRef = cast.positionRef
  return <><CastBar cast={cast} /><CastMenu cast={cast} /></>
}
const flush = async (ms = 0) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms) }) }
const open = async (over: Args = {}) => { render(<Harness {...over} />); await flush() }
const click = async (name: string | RegExp, role = 'button') => { fireEvent.click(screen.getByRole(role, { name })); await flush() }

beforeEach(async () => {
  await i18n.changeLanguage('en')
  vi.useFakeTimers()
  video = document.createElement('video')
  paused = vi.fn()
  document.body.append(video) // its events must reach the document
  started.mockClear()
  returned.mockReset()
  video.pause = paused as unknown as () => void
  Object.values(m).forEach(f => f.mockReset().mockResolvedValue(undefined))
  m.devices.mockResolvedValue([sala()])
  m.start.mockResolvedValue(session({ state: 'starting', position: 40, duration: 0 }))
  m.get.mockResolvedValue(session())
})
afterEach(() => { cleanup(); video.remove(); vi.useRealTimers() })

function LibraryPlayer({ file, hash = HASH }: { file: number; hash?: string }) {
  const [position, setPosition] = useState<number | null>(null)
  const [id, setId] = useState<number | null>(null)
  const torrent = { ...info, infoHash: hash }
  useResumePlayback({
    info: torrent, selectedFile: file, videoRef: { current: video }, libraryEntryID: id, privatePlayback: false,
    audioMode: false, blessed: true, resumePosition: position, setLibraryEntryID: setId,
    setResumePosition: setPosition, setShowResumePrompt: () => {},
  })
  return <><span data-testid="local">{id}/{position}</span>
    <Harness info={torrent} selectedFile={file} resumePosition={position} libraryEntryID={id} /></>
}

describe('play on TV', () => {
  const entry = { id: 7, infoHash: HASH.toUpperCase(), lastFileIndex: 0, primaryFileIndex: 1, resumeSeconds: 1200, durationSeconds: 3600 }
  it.each([[0, 0, 1200], [1, 0, 0], [0, -1, 0], [1, -1, 1200]])('matches file %i to library file %i before resuming here or on TV', async (file, lastFileIndex, position) => {
    m.library.mockResolvedValue({ ...entry, lastFileIndex })
    await openLibrary(file)
    expect(screen.getByTestId('local').textContent).toBe('7/' + (position || ''))
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ fileIndex: file, position }))
  })

  async function openLibrary(file: number) {
    const player = render(<LibraryPlayer file={file} />)
    await flush()
    return player
  }

  it('drops the local prompt after the saved episode changes', async () => {
    m.library.mockResolvedValue(entry)
    const { rerender } = await openLibrary(0)
    expect(screen.getByTestId('local').textContent).toBe('7/1200')
    rerender(<LibraryPlayer file={1} />)
    expect(screen.getByTestId('local').textContent).toBe('7/')
  })

  it.each(['file', 'torrent'])('ignores a late resume after changing the %s', async change => {
    let reply!: (v: typeof entry) => void
    m.library.mockReturnValueOnce(new Promise(resolve => { reply = resolve })).mockResolvedValue(null)
    const { rerender } = await openLibrary(0)
    rerender(change === 'file' ? <LibraryPlayer file={1} /> : <LibraryPlayer file={0} hash={'b'.repeat(40)} />)
    await act(async () => reply(entry))
    expect(screen.getByTestId('local').textContent).toBe(change === 'file' ? '7/' : '/')
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ position: 0 }))
  })

  it('starts at the current position, pauses here and follows the TV', async () => {
    video.currentTime = 40
    await open({ subtitle: { ...noSub, subActive: '123' } })
    await click('Play on TV')
    expect(screen.getByText(/chosen subtitle goes along/)).toBeInTheDocument()
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith({ deviceId: 1, infoHash: HASH, fileIndex: 0, position: 40, subtitleFileId: '123' })
    expect(screen.getByRole('status')).toHaveTextContent('Opening on Sala')
    expect(paused).toHaveBeenCalled()
    await flush(2000)
    expect(screen.getByRole('status')).toHaveTextContent('Playing on Sala')
    expect(positionRef.current).toEqual({ position: 100, duration: 1000 })
    expect(m.resume).toHaveBeenCalledWith(9, 100, 1000, 0)
    paused.mockClear()
    video.dispatchEvent(new Event('play'))
    expect(paused).toHaveBeenCalledOnce()
  })

  it('sends the subtitle sync offset in whole milliseconds', async () => {
    video.currentTime = 10
    const sidecars = [{ index: 3, format: 'srt' }] as SubtitleChoice['sidecars']
    await open({ subtitle: { ...noSub, sidecarIdx: 3, sidecars, subOffset: -1.5 } })
    await click('Play on TV')
    expect(screen.getByText(/sync offset is applied/)).toBeInTheDocument()
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ sidecarIndex: 3, subtitleOffsetMs: -1500 }))
  })

  // Regression: the TV began at zero and then overwrote the saved position.
  it.each([
    ['the saved position, while the resume prompt is open', { resumePosition: 3600 }, 3600],
    ['the last position here, when the video failed', { resumePosition: 3600, getPlayhead: () => 4000, videoRef: { current: null } }, 4000],
    ['zero, with nothing saved', {}, 0],
  ] as [string, Args, number][])('starts from %s', async (_, over, position) => {
    await open(over)
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ position }))
    expect(started).toHaveBeenCalledOnce()
    expect(m.resume).not.toHaveBeenCalled()
  })

  // Regression: with no <video> (it failed here), the second start went back to
  // the position saved before the first one, and progress with it.
  it('a second start goes on from where the TV was, with or without a video here', async () => {
    const holder: { current: HTMLVideoElement | null } = { current: null }
    function Player() {
      const [resumePosition, setResume] = useState<number | null>(3600)
      return <Harness videoRef={holder} resumePosition={resumePosition} onReturn={setResume} />
    }
    render(<Player />)
    await flush()
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    m.get.mockResolvedValue(session({ state: 'ended', reason: 'tv_lost', position: 5400 }))
    await flush(2000)
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start.mock.calls.map(c => c[0].position)).toEqual([3600, 5400])
    await flush(2000)
    // "Try again" mounts a fresh <video> at zero.
    holder.current = video
    act(() => { video.dispatchEvent(new Event('play')) })
    expect(video.currentTime).toBe(5400)
  })

  // Regression: the first play jumped back to the TV's position.
  it('going back to the beginning after the TV is respected', async () => {
    function Player() {
      const [resumePosition, setResume] = useState<number | null>(null)
      return <Harness videoRef={{ current: video }} resumePosition={resumePosition} onReturn={setResume} />
    }
    m.devices.mockResolvedValue([mine()])
    m.get.mockResolvedValue(session({ state: 'ended', reason: 'stopped_here', position: 5400 }))
    render(<Player />)
    await flush()
    await flush(2000)
    expect(video.currentTime).toBe(5400)
    video.currentTime = 0
    act(() => { video.dispatchEvent(new Event('play')) })
    expect(video.currentTime).toBe(0)
  })

  it('a film seen to its end starts over when sent again', async () => {
    video.currentTime = 300
    m.devices.mockResolvedValue([mine()])
    m.get.mockResolvedValue(session({ state: 'ended', reason: 'finished', position: 999 }))
    await open()
    await flush(2000)
    m.devices.mockResolvedValue([sala()])
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ position: 0 }))
  })

  it('the saved position is not used for another episode', async () => {
    const args = { info, videoRef: { current: video }, resumePosition: 3600 }
    const { rerender } = render(<Harness {...args} />)
    rerender(<Harness {...args} selectedFile={1} />)
    await flush()
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(m.start).toHaveBeenCalledWith(expect.objectContaining({ fileIndex: 1, position: 0 }))
  })

  it('an administrator stops, but never adopts, the session of somebody else', async () => {
    m.devices.mockResolvedValue([sala({ busy: true, session: session(), mine: false })])
    await open()
    expect(screen.queryByRole('status')).toBeNull()
    expect(paused).not.toHaveBeenCalled()
    await click('Play on TV')
    await click(/somebody else/, 'menuitem')
    expect(m.stop).toHaveBeenCalledWith('s1')
  })

  it('commands the TV', async () => {
    m.devices.mockResolvedValue([mine()])
    await open()
    await click('Pause on the TV')
    expect(m.command).toHaveBeenLastCalledWith('s1', 'pause', 0)
    await click('Forward 30 seconds')
    expect(m.command).toHaveBeenLastCalledWith('s1', 'seek', 130)
    m.get.mockResolvedValue(session({ state: 'paused', position: 990, notice: 'seek_failed' }))
    await flush(2000)
    expect(screen.getByText('The TV did not accept the new position.')).toBeInTheDocument()
    await click('Resume on the TV')
    expect(m.command).toHaveBeenLastCalledWith('s1', 'resume', 0)
    await click('Forward 30 seconds')
    expect(m.command).toHaveBeenLastCalledWith('s1', 'seek', 999)
    m.get.mockResolvedValue(session({ position: 10 }))
    await flush(2000)
    await click('Back 30 seconds')
    expect(m.command).toHaveBeenLastCalledWith('s1', 'seek', 0)
    const slider = screen.getByRole('slider')
    fireEvent.change(slider, { target: { value: '500' } })
    expect(m.command).toHaveBeenCalledTimes(5)
    fireEvent.pointerUp(slider)
    fireEvent.blur(slider)
    await flush()
    expect(m.command).toHaveBeenCalledTimes(6)
    expect(m.command).toHaveBeenLastCalledWith('s1', 'seek', 500)
  })

  it('continues here at the position of the TV, without playing by itself', async () => {
    m.devices.mockResolvedValue([mine()])
    await open()
    await click('Continue here')
    expect(m.stop).toHaveBeenCalledWith('s1')
    m.get.mockResolvedValue(session({ state: 'ended', reason: 'stopped_here', position: 321 }))
    await flush(2000)
    expect(video.currentTime).toBe(321)
    expect(positionRef.current?.position).toBe(321)
    const polls = m.get.mock.calls.length
    await flush(10000)
    expect(m.get).toHaveBeenCalledTimes(polls)
    act(() => { video.dispatchEvent(new Event('play')) })
    expect(screen.queryByRole('status')).toBeNull()
    expect(positionRef.current).toBeNull()
  })

  it('says why it ended; the end of the film does not move the video here', async () => {
    m.devices.mockResolvedValue([mine()])
    m.get.mockResolvedValue(session({ state: 'ended', reason: 'finished', position: 999 }))
    await open()
    await flush(2000)
    expect(screen.getByRole('status')).toHaveTextContent('The video reached its end.')
    expect(video.currentTime).toBe(0)
    expect(returned).toHaveBeenCalledWith(null)
    await click('Dismiss')
    expect(screen.queryByRole('status')).toBeNull()
    // Closing the player now must still save "watched", not the old position.
    expect(positionRef.current?.position).toBe(999)
  })

  it('a session the server forgot ends; a network failure is only retried', async () => {
    m.devices.mockResolvedValue([mine()])
    m.get.mockRejectedValueOnce(new Error('network'))
    await open()
    await flush(2000)
    expect(screen.getByRole('status')).toHaveTextContent('Playing on Sala')
    m.get.mockRejectedValueOnce({ response: { status: 404 } })
    await flush(2000)
    expect(screen.getByRole('status')).toHaveTextContent('no longer has this session')
  })

  it('a session of another file can be stopped but does not touch this one', async () => {
    m.devices.mockResolvedValue([mine({ fileIndex: 1, title: 'Other' })])
    await open()
    expect(screen.getByRole('status')).toHaveTextContent('Playing on Sala · Other')
    expect(paused).not.toHaveBeenCalled()
    expect(positionRef.current).toBeNull()
    expect(m.resume).not.toHaveBeenCalled()
    await click('Stop on the TV')
    expect(m.stop).toHaveBeenCalledWith('s1')
    await click('Play on TV')
    expect(screen.getByRole('menuitem')).toBeDisabled()
  })

  it('words a refusal', async () => {
    m.start.mockRejectedValue({ response: { data: { code: 'busy', error: 'raw' } } })
    await open()
    await click('Play on TV')
    await click(/Sala/, 'menuitem')
    expect(screen.getByRole('alert')).toHaveTextContent('This TV is in use.')
  })

  it('has no button where it cannot work', async () => {
    const local = { ...info, infoHash: 'local-Zm9v' } as TorrentInfo
    for (const over of [{ privatePlayback: true }, { audioMode: true }, { info: null }, { info: local }, { selectedFile: 2 }] as Args[]) {
      await open(over)
      expect(screen.queryByRole('button')).toBeNull()
      cleanup()
    }
    expect(m.devices).not.toHaveBeenCalled()
    m.devices.mockResolvedValueOnce([])
    await open()
    expect(screen.queryByRole('button')).toBeNull()
    cleanup()
    m.devices.mockRejectedValueOnce(new Error('x'))
    await open()
    expect(screen.queryByRole('button')).toBeNull()
  })
})

describe('castSubtitle', () => {
  const sidecars = [{ index: 3, format: 'srt' }, { index: 4, format: 'ass' }] as SubtitleChoice['sidecars']
  it.each([
    [{}, {}, 'none'],
    [{ embeddedSub: 1, subActive: '5' }, {}, 'none'],
    [{ subActive: '5' }, { subtitleFileId: '5' }, 'sent'],
    [{ subActive: 'auto:x' }, {}, 'dropped'],
    [{ sidecarIdx: 3 }, { sidecarIndex: 3 }, 'sent'],
    [{ sidecarIdx: 4 }, {}, 'dropped'],
    [{ customSubURL: 'blob:x', subActive: '5' }, {}, 'dropped'],
    [{ subActive: '5', subOffset: 0 }, { subtitleFileId: '5' }, 'sent'],
    [{ subActive: '5', subOffset: 1.5 }, { subtitleFileId: '5', subtitleOffsetMs: 1500 }, 'sent'],
    [{ subActive: '5', subOffset: -1.5 }, { subtitleFileId: '5', subtitleOffsetMs: -1500 }, 'sent'],
    [{ sidecarIdx: 3, subOffset: 1.5 }, { sidecarIndex: 3, subtitleOffsetMs: 1500 }, 'sent'],
    [{ sidecarIdx: 4, subOffset: 1.5 }, {}, 'dropped'],
  ] as const)('%o', (over, body, fate) => {
    expect(castSubtitle({ ...noSub, sidecars, ...over })).toEqual({ body, fate })
  })
})
