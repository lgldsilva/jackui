import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MediaTrack, StreamProbe, TorrentInfo } from '../../api/stream-types'
import i18n from '../../lib/i18n'
import { PlayerControlsPanel } from './PlayerControlsPanel'

const media = vi.hoisted(() => ({ mobile: false }))
vi.mock('../../lib/useMediaQuery', () => ({ useIsMobile: () => media.mobile, useMediaQuery: () => false }))

beforeAll(async () => { await i18n.changeLanguage('en-US') })
beforeEach(() => { media.mobile = false })
afterEach(cleanup)

const info: TorrentInfo = {
  infoHash: 'a'.repeat(40), name: 'Show', totalSize: 2048, files: [],
  peers: 7, seeders: 3, downRate: 1024, upRate: 0, progress: 0.5, primaryFile: 0,
}

const track = (index: number, language: string): MediaTrack => ({ index, language, codec: 'aac' } as MediaTrack)

type Props = Parameters<typeof PlayerControlsPanel>[0]

function setup(over: Partial<Props> = {}) {
  const noop = () => {}
  const props = {
    info, audioMode: false, currentFile: null, mediaFileIndices: [], mediaCursor: 0,
    onPrevMedia: noop, onNextMedia: noop, hasPrevMedia: false, hasNextMedia: false, currentEp: null,
    currentTime: 10, duration: 100, bufferedEnd: 40, bufferedRanges: [], subActive: null, subOffset: 0,
    playbackSpeed: 1, probe: null, onSeek: noop, sidecars: [], activeAudioIndex: null, selectAudio: noop,
    seamlessAudioOn: false, forceH264: false, burnSubTrack: null, isTranscoded: false, sidecarIdx: null,
    embeddedSub: null, subEnabled: true, autoSource: null, subLoading: false, subtitleLabel: 'Subtitles',
    vlcURL: 'vlc://x', directURL: 'http://x', streamURL: '/s', serverDownloadLoading: false,
    serverDownloadSuccess: false, subOpen: false, customSubName: null, subError: '', subResults: [],
    autoSub: null, autoFailed: false, formatTime: (s: number) => `${s}s`, adjustSubOffset: noop,
    resetSubOffset: noop, setPlaybackSpeed: vi.fn(), clearCustomSub: noop, setForceH264: noop,
    setBurnSubTrack: noop, setSidecarIdx: noop, setEmbeddedSub: noop, setSubActive: noop, setAutoSource: noop,
    openSubtitlePanel: vi.fn(), handleRequestFullscreen: vi.fn(), handleServerDownload: vi.fn(),
    handleLocalDownload: noop, localDownloadLoading: false, setSubOpen: noop,
    handleCustomSubtitleUpload: noop, pickSubtitle: noop,
    ...over,
  } as Props
  render(<PlayerControlsPanel {...props} />)
  return props
}

describe('PlayerControlsPanel toolbar', () => {
  it('has no mobile "Options" collapse any more — actions sit in one toolbar', () => {
    setup()
    expect(screen.queryByText(/Options/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Settings' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Download' })).toBeInTheDocument()
  })

  it('shows the audio-track shortcut only with 2+ audio tracks', () => {
    setup({ probe: { audio: [track(1, 'eng')], subtitles: [] } as StreamProbe })
    expect(screen.queryByRole('button', { name: 'Audio tracks' })).toBeNull()
    cleanup()
    setup({ probe: { audio: [track(1, 'eng'), track(2, 'por')], subtitles: [] } as StreamProbe })
    fireEvent.click(screen.getByRole('button', { name: 'Audio tracks' }))
    // Opens the ⚙ menu, which holds the track pickers.
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
    expect(screen.getByText('POR')).toBeInTheDocument()
  })

  it('speed lives in ⚙ and calls setPlaybackSpeed', () => {
    const props = setup()
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    const dialog = screen.getByRole('dialog', { name: 'Settings' })
    fireEvent.click(within(dialog).getByRole('button', { name: '1.5x' }))
    expect(props.setPlaybackSpeed).toHaveBeenCalledWith(1.5)
  })

  it('Escape closes the ⚙ popover without reaching the player shell', () => {
    const shellKey = vi.fn()
    document.addEventListener('keydown', shellKey)
    setup()
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    act(() => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull()
    expect(shellKey).not.toHaveBeenCalled()
    document.removeEventListener('keydown', shellKey)
  })

  it('subtitle sync controls appear in ⚙ only while an external subtitle is active', () => {
    setup({ subActive: 'blob:x', subOffset: 0.5 })
    // Toolbar chip: current offset, click resets it.
    expect(screen.getByRole('button', { name: /\+0\.5s/ })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    expect(within(screen.getByRole('dialog', { name: 'Settings' })).getByText('+0.5s')).toBeInTheDocument()
  })

  it('offers subtitle sync for a compatible sidecar, not for ASS', () => {
    const sidecars = [
      { index: 3, path: 'a.srt', size: 1, language: 'pt', format: 'srt' },
      { index: 4, path: 'a.ass', size: 1, language: 'pt', format: 'ass' },
    ] as Props['sidecars']
    setup({ sidecarIdx: 3, sidecars, subOffset: 0.5 })
    expect(screen.getByRole('button', { name: /\+0\.5s/ })).toBeInTheDocument()
    cleanup()
    setup({ sidecarIdx: 4, sidecars, subOffset: 0.5 })
    expect(screen.queryByRole('button', { name: /\+0\.5s/ })).toBeNull()
  })

  it('labels advance and delay according to the offset they apply', () => {
    const props = setup({ subActive: 'blob:x', subOffset: 0, adjustSubOffset: vi.fn() })
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    const dialog = screen.getByRole('dialog', { name: 'Settings' })
    const advance = within(dialog).getByRole('button', { name: 'Advance subtitle by 0.1s' })
    const delay = within(dialog).getByRole('button', { name: 'Delay subtitle by 0.1s' })
    expect(advance.getAttribute('title')).toBe('Advance subtitle by 0.1s')
    expect(delay.getAttribute('title')).toBe('Delay subtitle by 0.1s')
    fireEvent.click(advance)
    expect(props.adjustSubOffset).toHaveBeenLastCalledWith(-0.1)
    fireEvent.click(delay)
    expect(props.adjustSubOffset).toHaveBeenLastCalledWith(0.1)
  })

  it('download menu queues the torrent on the server', () => {
    const props = setup()
    fireEvent.click(screen.getByRole('button', { name: 'Download' }))
    const group = screen.getByRole('group', { name: 'Download' })
    // Direct download is a real <a download> to the stream URL.
    expect(within(group).getByRole('link').getAttribute('href')).toBe('/s')
    fireEvent.click(within(group).getByRole('button', { name: /server/i }))
    expect(props.handleServerDownload).toHaveBeenCalledOnce()
    expect(screen.queryByRole('group', { name: 'Download' })).toBeNull()
    // The chosen item unmounts with the panel: focus goes back to the trigger.
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Download' }))
  })

  it('a local file has no "download on server" (cache instead)', () => {
    setup({ info: { ...info, infoHash: 'local-Zm9v' } })
    fireEvent.click(screen.getByRole('button', { name: 'Download' }))
    expect(screen.queryByRole('button', { name: /server/i })).toBeNull()
  })

  it('the offset chip resets the subtitle offset', () => {
    const props = setup({ subActive: 'blob:x', subOffset: -0.3, resetSubOffset: vi.fn() })
    fireEvent.click(screen.getByRole('button', { name: /-0\.3s/ }))
    expect(props.resetSubOffset).toHaveBeenCalledOnce()
  })

  it('clicking inside the ⚙ popover keeps it open; outside closes it', () => {
    setup()
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    const dialog = screen.getByRole('dialog', { name: 'Settings' })
    fireEvent.pointerDown(within(dialog).getByRole('button', { name: '2x' }))
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
    fireEvent.pointerDown(document.body)
    expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull()
  })

  it('Escape hands focus back to the ⚙ trigger', () => {
    setup()
    const trigger = screen.getByRole('button', { name: 'Settings' })
    fireEvent.click(trigger)
    act(() => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(document.activeElement).toBe(trigger)
  })

  it('on mobile ⚙ opens as a bottom sheet (not the anchored popover)', () => {
    media.mobile = true
    const props = setup()
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
    const sheet = screen.getByRole('dialog', { name: 'Settings' })
    expect(sheet.getAttribute('style') ?? '').not.toContain('position: fixed')
    fireEvent.click(within(sheet).getByRole('button', { name: '0.75x' }))
    expect(props.setPlaybackSpeed).toHaveBeenCalledWith(0.75)
  })

  it('Escape closes the external-player menu without reaching the player shell', () => {
    const shellKey = vi.fn()
    document.addEventListener('keydown', shellKey)
    setup()
    const trigger = screen.getByRole('button', { name: /choose/i })
    fireEvent.click(trigger)
    expect(screen.getByRole('menu')).toBeInTheDocument()
    act(() => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(screen.queryByRole('menu')).toBeNull()
    expect(shellKey).not.toHaveBeenCalled()
    document.removeEventListener('keydown', shellKey)
  })

  it('hides fullscreen and episode time in audio mode', () => {
    setup({ audioMode: true })
    expect(screen.queryByRole('button', { name: /fullscreen/i })).toBeNull()
  })
})

it('shows both independent results by the active subtitle', () => {
  setup({ subActive: '71', subtitleCheck: { language: 'no', video: 'suspect' } })
  expect(screen.getByText(/Language: mismatch/)).toHaveTextContent(/Video: duration looks unusual/)
})
