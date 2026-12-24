import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from './i18n'
import { opensInGoogle, openInGoogle, ownsFile, publicationFileURL, rowOfFile, savableDownload, saveToDevice, torrentFileURL } from './saveToDevice'

const mocks = vi.hoisted(() => ({ token: vi.fn(), download: vi.fn(), google: vi.fn() }))
vi.mock('../api/http', async original => ({ ...await original<object>(), fetchMediaToken: mocks.token }))
vi.mock('../api/local-download', () => ({ downloadLocalFile: mocks.download }))
vi.mock('../api/publication', () => ({ publicationGoogleURL: mocks.google }))

const url = torrentFileURL('a'.repeat(40), 3)
const answer = vi.fn()
beforeEach(async () => {
  await i18n.changeLanguage('pt')
  localStorage.setItem('jackui:auth.access', JSON.stringify('ACCESS'))
  mocks.token.mockResolvedValue('MEDIA')
  mocks.download.mockResolvedValue({ success: true })
  answer.mockResolvedValue({ ok: true, status: 206 })
  vi.stubGlobal('fetch', answer)
})
afterEach(() => { vi.unstubAllGlobals(); vi.resetAllMocks(); localStorage.clear() })
const said = (key: string) => i18n.t('saveFile.errors.' + key)

describe('what may be saved', () => {
  const d = { userId: 1, status: 'completed', keepSeeding: false } as const
  it('is a finished download of the user', () => {
    expect(savableDownload(d, 1)).toBe(true)
    expect(savableDownload(d, undefined)).toBe(true) // authentication off
    expect(savableDownload({ ...d, userId: 2 }, 1)).toBe(false)
    expect(savableDownload({ ...d, status: 'downloading' }, 1)).toBe(false)
    expect(ownsFile({ ...d, keepSeeding: true }, 1)).toBe(false)
  })
  it('finds the row of a file: its own, else the whole torrent, never another user\'s', () => {
    const whole = { ...d, fileIndex: -2 }, one = { ...d, fileIndex: 1 }, other = { ...d, userId: 2, fileIndex: 0 }
    expect(rowOfFile(1, whole, [whole, one])).toBe(one)
    expect(rowOfFile(0, whole, [other, one])).toBe(whole)
    expect(rowOfFile(0, one, [other])).toBeUndefined()
  })
  it('opens in Google only when Google can read it', () => {
    const p = { state: 'remote_verified', accountId: 'a', logicalId: 'l' }
    const dest = { accountId: 'a', logicalId: 'l' }
    expect(opensInGoogle(p, [dest])).toBe(true)
    expect(opensInGoogle(p, [{ ...dest, encrypted: true }])).toBe(false)
    expect(opensInGoogle(p, [])).toBe(false)
    expect(opensInGoogle({ ...p, state: 'publishing' }, [dest])).toBe(false)
  })
})

describe('saveToDevice', () => {
  it('asks for one byte and then downloads the same address, with the media token', async () => {
    await saveToDevice(url, 'filme.mkv')
    const address = url + '&token=MEDIA'
    expect(answer).toHaveBeenCalledWith(address, expect.objectContaining({ headers: { Range: 'bytes=0-0' } }))
    expect(answer.mock.calls[0][1].signal.aborted).toBe(true) // never the whole file
    expect(mocks.download).toHaveBeenCalledWith(address, 'filme.mkv')
  })
  it('needs no token when the server has no authentication', async () => {
    mocks.token.mockResolvedValue('')
    await saveToDevice(publicationFileURL('x/y'), 'a')
    expect(mocks.download).toHaveBeenCalledWith('/api/publication/intents/x%2Fy/file', 'a')
  })
  it.each([[403, 'notAllowed'], [404, 'notFound'], [409, 'notReady'], [502, 'unavailable'], [503, 'unavailable'], [500, 'generic']])(
    'says why on %i and starts nothing', async (status, key) => {
      answer.mockResolvedValue({ ok: false, status })
      await expect(saveToDevice(url, 'a')).rejects.toThrow(said(key))
      expect(mocks.download).not.toHaveBeenCalled()
    })
  it('starts nothing without a network or a token', async () => {
    answer.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(saveToDevice(url, 'a')).rejects.toThrow(said('generic'))
    mocks.token.mockRejectedValueOnce(new Error('500'))
    await expect(saveToDevice(url, 'a')).rejects.toThrow(said('generic'))
    expect(mocks.download).not.toHaveBeenCalled()
  })
  it('reports what the desktop app answers, but not a cancelled dialog', async () => {
    mocks.download.mockResolvedValueOnce({ error: 'disk full' }).mockResolvedValueOnce({ cancelled: true })
    await expect(saveToDevice(url, 'a')).rejects.toThrow('disk full')
    await expect(saveToDevice(url, 'a')).resolves.toBeUndefined()
  })
})

describe('openInGoogle', () => {
  const tab = () => ({ opener: {}, location: { href: '' }, close: vi.fn() })
  it('opens the tab before asking for the address, and cuts its way back', async () => {
    const t = tab()
    vi.stubGlobal('open', vi.fn(() => t))
    mocks.google.mockResolvedValue('https://drive.google.com/file/d/1/view')
    const work = openInGoogle('p')
    expect(globalThis.open).toHaveBeenCalledWith('', '_blank')
    await work
    expect(t).toMatchObject({ opener: null, location: { href: 'https://drive.google.com/file/d/1/view' } })
  })
  it('closes the tab when refused', async () => {
    const t = tab()
    vi.stubGlobal('open', vi.fn(() => t))
    mocks.google.mockRejectedValueOnce({ response: { status: 403 } }).mockRejectedValueOnce(new Error('net'))
    await expect(openInGoogle('p')).rejects.toThrow(said('notAllowed'))
    await expect(openInGoogle('p')).rejects.toThrow(said('generic'))
    expect(t.close).toHaveBeenCalledTimes(2)
  })
  it('tells about a blocked tab', async () => {
    vi.stubGlobal('open', vi.fn(() => null))
    await expect(openInGoogle('p')).rejects.toThrow(said('popup'))
    expect(mocks.google).not.toHaveBeenCalled()
  })
})
