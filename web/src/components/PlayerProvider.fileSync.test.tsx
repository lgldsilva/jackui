import { setMediaMode } from '../lib/mediaMode'
import { savePlaylistSnapshot } from './player/playlistSnapshot'
import { act, cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter, useLocation, useNavigate, type NavigateFunction } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PlayerModalProps } from './player/playerTypes'

const modal = vi.hoisted(() => ({ props: null as PlayerModalProps | null }))
vi.mock('./PlayerModal', () => ({
  default: (p: PlayerModalProps) => { modal.props = p; return <div data-testid="player" /> },
}))
vi.mock('../api/client', async (orig) => ({
  ...(await orig<typeof import('../api/client')>()),
  streamAdd: vi.fn().mockResolvedValue({}),
  libraryList: vi.fn().mockResolvedValue([]),
}))

const auth = vi.hoisted(() => ({ isAuthenticated: true }))
vi.mock('../auth/AuthContext', () => ({ useAuthOptional: () => ({ ...auth }) }))

import PlayerProvider, { usePlayer } from './PlayerProvider'

const HASH = 'a'.repeat(40)
let loc = ''
let navigate: NavigateFunction = () => {}
let api: ReturnType<typeof usePlayer> | null = null

function Probe() {
  const l = useLocation()
  loc = l.search
  navigate = useNavigate()
  api = usePlayer()
  return null
}

function mount(initial = '/') {
  render(
    <MemoryRouter initialEntries={[initial]}>
      <PlayerProvider><Probe /></PlayerProvider>
    </MemoryRouter>,
  )
}

const result = { title: 'Show', infoHash: HASH, magnetUri: `magnet:?xt=urn:btih:${HASH}` } as never

describe('PlayerProvider ?f= sync within one torrent (#200)', () => {
  afterEach(() => { cleanup(); modal.props = null; localStorage.clear() })

  it('restores a cold playlist passively and lets a manual play claim priority', async () => {
    savePlaylistSnapshot('saved', [{
      id: 1, playlistId: 1, position: 0, title: 'Film.mp4', infoHash: HASH, fileIndex: 0,
      magnet: 'magnet:?xt=urn:btih:' + HASH, addedAt: new Date().toISOString(),
    }], 0)
    mount()
    await screen.findByTestId('player')
    expect(modal.props?.passive).toBe(true)
    await act(async () => { api!.playSingle(result, 0) })
    expect(modal.props?.passive).toBe(false)
  })

  it('writes ?f= when the user switches file inside the open player', async () => {
    mount()
    await act(async () => { api!.playSingle(result, 0) })
    await screen.findByTestId('player')
    expect(new URLSearchParams(loc).get('f')).toBe('0')

    await act(async () => { modal.props!.onFileSelected?.(3) })
    const q = new URLSearchParams(loc)
    expect(q.get('play')).toBe(HASH)
    expect(q.get('f')).toBe('3')
  })

  it('asks for the opening file again after another one was picked inside the player', async () => {
    mount()
    await act(async () => { api!.playSingle(result, 2) })
    await screen.findByTestId('player')
    const first = modal.props!.fileRequest
    await act(async () => { modal.props!.onFileSelected?.(3) })
    expect(modal.props!.fileRequest).toBe(first)

    await act(async () => { api!.playSingle(result, 2) })
    expect(modal.props!.initialFileIndex).toBe(2)
    expect(modal.props!.fileRequest).not.toBe(first)
    expect(new URLSearchParams(loc).get('f')).toBe('2')
  })

  it.each([
    ['Previous has no item to go to', false, 'none'],
    ['Previous has no item to go to, after Cinema/Music', true, 'none'],
    ['the item repeats', false, 'one'],
    ['the item repeats, after Cinema/Music', true, 'one'],
  ])('keeps the picked file when %s', async (_, switched, repeat) => {
    setMediaMode('video')
    mount()
    const item = (id: number, fileIndex: number) => ({
      id, playlistId: 1, position: id, title: 'Show', infoHash: HASH, fileIndex, magnet: `magnet:?xt=urn:btih:${HASH}`, addedAt: '',
    })
    await act(async () => { api!.playPlaylist('list', [item(1, 2), item(2, 5)]) })
    await screen.findByTestId('player')
    const first = modal.props!.fileRequest
    await act(async () => { modal.props!.onFileSelected?.(0) })
    if (switched) await act(async () => { setMediaMode('audio') })
    while (modal.props!.repeat !== repeat) await act(async () => { api!.cycleRepeat() })
    await act(async () => { repeat === 'one' ? modal.props!.onPlaylistAdvance?.() : modal.props!.onPlaylistPrevious?.() })
    expect(modal.props!.fileRequest).toBe(first)
    expect(modal.props!.initialFileIndex).toBe(0)
    expect(new URLSearchParams(loc).get('f')).toBe('0')

    while (modal.props!.repeat !== 'none') await act(async () => { api!.cycleRepeat() })
    await act(async () => { modal.props!.onPlaylistAdvance?.() })
    expect(modal.props!.initialFileIndex).toBe(5)
    expect(modal.props!.fileRequest).not.toBe(first)
  })

  it('does not carry the picked file to another source without a hash', async () => {
    setMediaMode('video')
    mount()
    const link = (n: number) => ({ title: 'Show', infoHash: '', magnetUri: '', link: `https://example.test/${n}.torrent` }) as never
    await act(async () => { api!.playSingle(link(1), 2) })
    await screen.findByTestId('player')
    await act(async () => { modal.props!.onFileSelected?.(3) })
    await act(async () => { api!.playSingle(link(2), 2) })
    await act(async () => { setMediaMode('audio') })
    expect(modal.props!.initialFileIndex).toBe(2)
  })

  it('keeps the file picked inside the player when switching between Cinema and Music', async () => {
    setMediaMode('video')
    mount()
    await act(async () => { api!.playSingle(result, 2) })
    await screen.findByTestId('player')
    await act(async () => { modal.props!.onFileSelected?.(3) })
    await act(async () => { setMediaMode('audio') })
    expect(modal.props!.audioMode).toBe(true)
    expect(modal.props!.initialFileIndex).toBe(3)
    expect(new URLSearchParams(loc).get('f')).toBe('3')

    await act(async () => { api!.playSingle(result, 2) })
    expect(modal.props!.initialFileIndex).toBe(2)
  })

  it('goes back to the opening file when the address asks for it', async () => {
    mount()
    await act(async () => { api!.playSingle(result, 2) })
    await screen.findByTestId('player')
    const first = modal.props!.fileRequest
    await act(async () => { modal.props!.onFileSelected?.(3) })
    await act(async () => { navigate(`/?play=${HASH}&f=2`) })
    expect(modal.props!.initialFileIndex).toBe(2)
    expect(modal.props!.fileRequest).not.toBe(first)
  })

  it('goes on playing while minimized when another screen is opened, and closes otherwise', async () => {
    mount()
    await act(async () => { api!.playSingle(result, 2) })
    await screen.findByTestId('player')
    const mini = document.createElement('div')
    mini.setAttribute('data-mini-player', '')
    document.body.append(mini)
    await act(async () => { navigate('/library') })
    expect(screen.getByTestId('player')).toBeInTheDocument()
    expect(loc).toBe('')
    // Back to the address where it started: the same playback, not a new request.
    const request = modal.props!.fileRequest
    await act(async () => { navigate(-1) })
    expect(modal.props!.fileRequest).toBe(request)
    expect(modal.props!.passive).toBe(false)

    // Nor does going back bring an earlier file over the one playing now.
    await act(async () => { navigate('/library') })
    await act(async () => { api!.playSingle(result, 4) })
    await act(async () => { navigate(-1) })
    expect(modal.props!.initialFileIndex).toBe(4)

    mini.remove()
    await act(async () => { navigate('/library') })
    expect(screen.queryByTestId('player')).not.toBeInTheDocument()
  })

  it('does not keep a list restored before sign-in on the login screen', async () => {
    savePlaylistSnapshot('saved', [{
      id: 1, playlistId: 1, position: 0, title: 'Film.mp4', infoHash: HASH, fileIndex: 0,
      magnet: 'magnet:?xt=urn:btih:' + HASH, addedAt: new Date().toISOString(),
    }], 0)
    auth.isAuthenticated = false
    const mini = document.createElement('div')
    mini.setAttribute('data-mini-player', '')
    try {
      mount()
      await screen.findByTestId('player')
      document.body.append(mini)
      await act(async () => { navigate('/login', { replace: true }) })
      expect(screen.queryByTestId('player')).not.toBeInTheDocument()
    } finally {
      auth.isAuthenticated = true
      mini.remove()
    }
  })

  it('closes the minimized player when the session ends', async () => {
    const mini = document.createElement('div')
    mini.setAttribute('data-mini-player', '')
    document.body.append(mini)
    try {
      mount()
      await act(async () => { api!.playSingle(result, 2) })
      await screen.findByTestId('player')
      auth.isAuthenticated = false
      await act(async () => { navigate('/login') })
      expect(screen.queryByTestId('player')).not.toBeInTheDocument()
    } finally {
      auth.isAuthenticated = true
      mini.remove()
    }
  })

  it('switches the open player to a ?f= changed externally for the same torrent', async () => {
    mount()
    await act(async () => { api!.playSingle(result, 0) })
    await screen.findByTestId('player')

    await act(async () => { navigate(`/?play=${HASH}&f=5`) })
    expect(modal.props!.initialFileIndex).toBe(5)
    expect(modal.props!.result?.infoHash).toBe(HASH)
  })
})
