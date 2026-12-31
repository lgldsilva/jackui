import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, clearMediaToken, fetchMediaToken, type SearchResult } from '../api/client'
import { jwtExpiry } from '../api/jwtExp'
import i18n from '../lib/i18n'
import PlayerModal from './PlayerModal'

const auth = vi.hoisted(() => ({ enabled: true }))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => auth, useAuthOptional: () => auth, getAccessToken: () => '',
}))
vi.mock('../lib/diag', () => ({ clientLog: vi.fn() }))

const minute = 60_000
const a = 'a'.repeat(40)
const b = 'b'.repeat(40)
const original = api.defaults.adapter
const retry = { name: i18n.t('player.modal.tryAgain') }
const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(0) })
const token = (minutes: number) => 'header.' + btoa(JSON.stringify({ exp: (Date.now() + minutes * minute) / 1000 })) + '.sig'
const issue = vi.fn(async () => ({ token: token(31) }))
const add = vi.fn(async (hash: string) => album(hash))
const preview = vi.fn(async (): Promise<ReturnType<typeof album> | null> => null)

function album(infoHash: string) {
  const file = { index: 0, path: 'Track.mp3', isAudio: true, isVideo: false, size: 100, downloaded: 100, progress: 1 }
  return { infoHash, name: 'Album ' + infoHash[0], files: [file, { ...file, index: 1, path: 'Other.mp3' }], progress: 1, primaryFile: 0 }
}

function modal(infoHash: string, initialFileIndex?: number) {
  const result = { infoHash, title: album(infoHash).name, magnetUri: 'magnet:?xt=urn:btih:' + infoHash } as SearchResult
  return <PlayerModal privatePlayback audioMode initialFileIndex={initialFileIndex} result={result} onClose={() => {}} />
}

function pending<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(accept => { resolve = accept })
  return { promise, finish: (value: T) => act(async () => { resolve(value) }) }
}

async function answer(url: string, body: string) {
  if (url === '/auth/media-token') return issue()
  if (url === '/stream/add') return add(JSON.parse(body).infoHash)
  if (url.startsWith('/stream/metadata/')) return preview()
  if (url.startsWith('/stream/probe/')) return { audio: [], subtitles: [] }
  if (url === '/settings/subtitles') return { auto_fetch: false }
  return []
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2026, 0, 1))
  clearMediaToken()
  auth.enabled = true
  issue.mockReset()
  add.mockReset()
  preview.mockReset()
  vi.spyOn(globalThis, 'scrollTo').mockImplementation(() => {})
  vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('offline'))
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {})
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  api.defaults.adapter = async config => {
    const data = await answer(config.url ?? '', config.data)
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
})

afterEach(async () => {
  cleanup()
  await settle()
  api.defaults.adapter = original
  clearMediaToken()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

async function pausedAlbum() {
  const view = render(modal(a))
  await settle()
  const audio = view.container.querySelector('audio')!
  expect(audio.src).toContain('/' + a + '/0?token=')
  fireEvent.playing(audio)
  audio.currentTime = 87
  fireEvent.pause(audio)
  const url = audio.src
  const cover = () => view.container.querySelector<HTMLImageElement>('img[src*="/stream/artwork/"]')?.src
  const artwork = cover()
  expect(artwork).toContain('/' + a + '/0?token=')
  for (const method of [audio.pause, audio.load, audio.play]) vi.mocked(method).mockClear()
  const unchanged = () => {
    expect(view.container.querySelector('audio')).toBe(audio)
    expect.soft(audio.src).toBe(url)
    expect.soft(cover()).toBe(artwork)
    expect.soft(audio.currentTime).toBe(87)
    expect.soft(audio.pause).not.toHaveBeenCalled()
    expect.soft(audio.load).not.toHaveBeenCalled()
    expect.soft(audio.play).not.toHaveBeenCalled()
  }
  return { ...view, audio, unchanged, cover }
}

it('retries a cold add with the cache renewed by another consumer after the player token expired', async () => {
  add.mockRejectedValueOnce(new Error('add failed'))
  const old = token(31)
  const view = render(modal(a))
  await settle()
  expect(await fetchMediaToken()).toBe(old)
  expect(view.container.querySelector('audio')).toBeNull()
  vi.setSystemTime(Date.now() + 60 * minute)
  expect(jwtExpiry(old)).toBeLessThan(Date.now())
  const renewed = await fetchMediaToken()
  expect(renewed).not.toBe(old)
  fireEvent.click(view.getByRole('button', retry))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(new URL(view.container.querySelector('audio')!.src).searchParams.get('token')).toBe(renewed)
})

it.each(['retry', 'switch'])('keeps paused A untouched during a %s until B opens with its own token', async kind => {
  const view = await pausedAlbum()
  if (kind === 'retry') {
    add.mockRejectedValueOnce(new Error('add failed'))
    view.rerender(modal(b))
    await settle()
    expect(view.getByText('add failed')).toBeTruthy()
    view.unchanged()
  }
  vi.setSystemTime(Date.now() + 2 * minute)
  const adding = pending<ReturnType<typeof album>>()
  const renewing = pending<{ token: string }>()
  add.mockReturnValueOnce(adding.promise)
  issue.mockReturnValueOnce(renewing.promise)
  if (kind === 'retry') fireEvent.click(view.getByRole('button', retry))
  else view.rerender(modal(b))
  await settle()
  expect(add).toHaveBeenLastCalledWith(b)
  expect(issue).toHaveBeenCalledTimes(2)
  view.unchanged()
  const renewed = token(360)
  await renewing.finish({ token: renewed })
  expect(await fetchMediaToken()).toBe(renewed)
  view.unchanged()
  await adding.finish(album(b))
  expect(view.audio.src).toContain('/' + b + '/0?token=')
  expect(new URL(view.audio.src).searchParams.get('token')).toBe(renewed)
  expect(view.audio.play).toHaveBeenCalledTimes(1)
})

it.each(['retry', 'switch'])('applies track 1 only to B on %s while A stays on track 0', async kind => {
  const view = await pausedAlbum()
  const adding = pending<ReturnType<typeof album>>()
  if (kind === 'retry') add.mockRejectedValueOnce(new Error('add failed'))
  add.mockReturnValueOnce(adding.promise)
  view.rerender(modal(b, 1))
  await settle()
  view.unchanged()
  if (kind === 'retry') {
    fireEvent.click(view.getByRole('button', retry))
    await settle()
    view.unchanged()
  }
  await adding.finish(album(b))
  expect(view.audio.src).toContain('/' + b + '/1?token=')
  expect(view.audio.play).toHaveBeenCalledTimes(1)
})

it('uses the token already renewed by another consumer when switching to B', async () => {
  const view = await pausedAlbum()
  vi.setSystemTime(Date.now() + 60 * minute)
  const renewed = await fetchMediaToken()
  view.rerender(modal(b))
  await settle()
  expect(new URL(view.audio.src).searchParams.get('token')).toBe(renewed)
  expect(view.audio.src).toContain('/' + b + '/0?token=')
  expect(issue).toHaveBeenCalledTimes(2)
})

it('drops A at the metadata preview and waits for both the add and the credential', async () => {
  const view = await pausedAlbum()
  const c = 'c'.repeat(40)
  vi.setSystemTime(Date.now() + 2 * minute)
  const adding = pending<ReturnType<typeof album>>()
  const renewing = pending<{ token: string }>()
  add.mockReturnValueOnce(adding.promise)
  issue.mockReturnValueOnce(renewing.promise)
  preview.mockResolvedValueOnce(album(c))
  view.rerender(modal(c))
  await settle()
  expect(preview).toHaveBeenCalled()
  expect(view.audio.hasAttribute('src')).toBe(false)
  expect(view.audio.load).toHaveBeenCalledTimes(1)
  await adding.finish(album(c))
  expect(view.audio.hasAttribute('src')).toBe(false)
  expect(view.audio.play).not.toHaveBeenCalled()
  await renewing.finish({ token: 'next' })
  expect(view.audio.src).toContain('/' + c + '/0?token=next')
})

it.each(['rejected', 'empty'])('blocks B after %s renewal and retries without another add', async failure => {
  const view = await pausedAlbum()
  vi.setSystemTime(Date.now() + 2 * minute)
  if (failure === 'empty') issue.mockResolvedValueOnce({ token: '' })
  else issue.mockRejectedValueOnce(new Error('offline'))
  view.rerender(modal(b))
  await settle()
  expect(view.audio.hasAttribute('src')).toBe(false)
  expect(view.getByText(i18n.t('player.modal.streamStartFailed'))).toBeTruthy()
  issue.mockResolvedValueOnce({ token: 'retry-token' })
  fireEvent.click(view.getByRole('button', retry))
  await settle()
  expect(add).toHaveBeenCalledTimes(2)
  expect(issue).toHaveBeenCalledTimes(3)
  expect(view.queryByRole('button', retry)).toBeNull()
  expect(view.audio.src).toContain('/' + b + '/0?token=retry-token')
})

it('retries a failed credential while the add is pending and publishes it with the preview', async () => {
  const view = await pausedAlbum()
  const d = 'd'.repeat(40)
  vi.setSystemTime(Date.now() + 2 * minute)
  const adding = pending<ReturnType<typeof album>>()
  const metadata = pending<ReturnType<typeof album>>()
  preview.mockReturnValueOnce(metadata.promise)
  add.mockReturnValueOnce(adding.promise)
  issue.mockRejectedValueOnce(new Error('offline'))
  view.rerender(modal(d))
  await settle()
  view.unchanged()
  issue.mockResolvedValueOnce({ token: 'new-token' })
  fireEvent.click(view.getByRole('button', retry))
  await settle()
  expect(issue).toHaveBeenCalledTimes(3)
  expect(add).toHaveBeenCalledTimes(2)
  view.unchanged()
  await metadata.finish(album(d))
  expect(view.cover()).toContain('/' + d + '/0?token=new-token')
  expect(view.audio.hasAttribute('src')).toBe(false)
  await adding.finish(album(d))
  expect(view.audio.src).toContain('/' + d + '/0?token=new-token')
})

it('plays private audio without a token when auth is off', async () => {
  auth.enabled = false
  issue.mockRejectedValueOnce({ response: { status: 404 } })
  const view = render(modal(a))
  await settle()
  expect(view.queryByRole('button', retry)).toBeNull()
  expect(view.container.querySelector('audio')?.getAttribute('src')).toBe('/api/stream/' + a + '/0?incognito=1')
})
