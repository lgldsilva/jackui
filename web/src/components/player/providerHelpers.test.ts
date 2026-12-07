import { describe, it, expect, vi } from 'vitest'
import { parseFileIndex, parsePositiveInt, applyPlayHash, fileParam, urlFileSwitch, magnetMatchesHash, parsePlayHint, isPublicTrackerHost, playResolvedFromLibrary, type PlayUrlDeps } from './providerHelpers'

function deps(over: Partial<PlayUrlDeps> = {}): PlayUrlDeps {
  return {
    playSingle: vi.fn(),
    playPlaylist: vi.fn(),
    close: vi.fn(),
    hasCurrent: false,
    loadSnapshot: () => null,
    isLocalHash: () => false,
    parseLocalHash: () => null,
    setLastSynced: vi.fn(),
    ...over,
  }
}

describe('parseFileIndex', () => {
  it('keeps 0 (first file in a season pack)', () => {
    expect(parseFileIndex('0')).toBe(0)
  })
  it('parses a positive index', () => {
    expect(parseFileIndex('3')).toBe(3)
  })
  it('treats missing, negative, and garbage as unset', () => {
    expect(parseFileIndex(null)).toBeUndefined()
    expect(parseFileIndex('')).toBeUndefined()
    expect(parseFileIndex('-1')).toBeUndefined()
    expect(parseFileIndex('nope')).toBeUndefined()
  })
})

describe('parsePositiveInt still rejects 0', () => {
  it('does not treat file-index 0 as a seek/count value', () => {
    expect(parsePositiveInt('0')).toBeUndefined()
    expect(parsePositiveInt('4')).toBe(4)
  })
})

describe('applyPlayHash file index', () => {
  it('passes f=0 through to playSingle on a local deep-link', () => {
    const d = deps({
      isLocalHash: () => true,
      parseLocalHash: () => ({ path: 'Season/E01.mkv' }),
    })
    applyPlayHash('local-abc', '0', '12.5', d)
    expect(d.playSingle).toHaveBeenCalledWith(expect.objectContaining({ infoHash: 'local-abc' }), 0, 12.5, true)
  })
  it('omits the file index when f is missing', () => {
    const d = deps({
      isLocalHash: () => true,
      parseLocalHash: () => ({ path: 'movie.mkv' }),
    })
    applyPlayHash('local-abc', null, null, d)
    expect(d.playSingle).toHaveBeenCalledWith(expect.anything(), undefined, undefined, true)
  })
})

describe('fileParam', () => {
  it.each([[undefined, null], [-1, null], [0, '0'], [7, '7']] as const)('%s → %s', (i, want) => {
    expect(fileParam(i)).toBe(want)
  })
})

describe('urlFileSwitch', () => {
  const H = 'h'
  it('switches when only ?f moved for the synced torrent', () => {
    expect(urlFileSwitch(H, '3', { hash: H, file: '0' })).toBe(3)
  })
  it.each([
    ['different torrent', H, '3', { hash: 'x', file: '0' }],
    ['no hash', null, '3', { hash: null, file: '0' }],
    ['unchanged ?f', H, '0', { hash: H, file: '0' }],
    ['invalid ?f', H, 'abc', { hash: H, file: '0' }],
    ['removed ?f', H, null, { hash: H, file: '0' }],
  ])('no switch: %s', (_n, h, f, last) => {
    expect(urlFileSwitch(h, f, last)).toBeUndefined()
  })
})

const H = 'a'.repeat(40)

describe('magnetMatchesHash', () => {
  it('accepts a magnet whose btih is the hash (case-insensitive)', () => {
    expect(magnetMatchesHash(`magnet:?xt=urn:btih:${H.toUpperCase()}&tr=x`, H)).toBe(true)
  })
  it('rejects a different hash or a non-magnet', () => {
    expect(magnetMatchesHash(`magnet:?xt=urn:btih:${'b'.repeat(40)}`, H)).toBe(false)
    expect(magnetMatchesHash(`https://evil/?xt=urn:btih:${H}`, H)).toBe(false)
  })
})

describe('parsePlayHint sanitizes the magnet (SSRF guard)', () => {
  it('drops web sources, peers and non-http/udp trackers; keeps xt, dn, tr', () => {
    const evil = `magnet:?xt=urn:btih:${H}&dn=Movie&tr=udp://t.example.com:1337&tr=https://t2.example.org/announce`
      + '&xs=http://192.168.0.100:81/x&as=http://10.0.0.1/a&ws=http://127.0.0.1:8989/&x.pe=10.0.0.2:6881&tr=file:///etc/passwd'
    const m = parsePlayHint(H, evil, null, null).magnet!
    const p = new URLSearchParams(m.slice('magnet:?'.length))
    expect(m.startsWith('magnet:?')).toBe(true)
    expect(p.getAll('xt')).toEqual([`urn:btih:${H}`])
    expect(p.get('dn')).toBe('Movie')
    expect(p.getAll('tr')).toEqual(['udp://t.example.com:1337', 'https://t2.example.org/announce'])
    for (const k of ['xs', 'as', 'ws', 'x.pe']) expect(p.has(k)).toBe(false)
  })
})

describe('isPublicTrackerHost', () => {
  it.each([
    ['tracker.opentrackr.org', true], ['open.demonii.com', true], ['93.158.213.92', true],
    ['localhost', false], ['127.0.0.1', false], ['10.1.2.3', false], ['172.20.0.1', false],
    ['192.168.0.100', false], ['169.254.1.1', false], ['100.64.0.1', false], ['0.0.0.0', false],
    ['[::1]', false], ['[fd00::1]', false], ['nas.lan', false], ['printer.local', false],
    ['gitea.internal', false], ['2130706433', false], ['intranet', false], ['999.1.1.1', false],
  ])('%s → %s', (host, ok) => { expect(isPublicTrackerHost(host)).toBe(ok) })

  it('a LAN tracker in a crafted hint is dropped, public ones kept', () => {
    const m = parsePlayHint(H, `magnet:?xt=urn:btih:${H}&tr=http://192.168.0.100:81/x&tr=udp://127.0.0.1:6969&tr=http://2130706433/a&tr=udp://tracker.opentrackr.org:1337/announce`, null, null).magnet!
    expect(new URLSearchParams(m.slice(8)).getAll('tr')).toEqual(['udp://tracker.opentrackr.org:1337/announce'])
  })
})

describe('parsePlayHint', () => {
  it('drops a magnet for other content but keeps name/kind', () => {
    const h = parsePlayHint(H, `magnet:?xt=urn:btih:${'b'.repeat(40)}`, 'Name', 'audio')
    expect(h).toEqual({ magnet: undefined, name: 'Name', kind: 'audio' })
  })
  it('ignores an unknown kind and blank name', () => {
    expect(parsePlayHint(H, null, '  ', 'other')).toEqual({ magnet: undefined, name: undefined, kind: undefined })
  })
})

describe('playResolvedFromLibrary with a hint', () => {
  const magnet = `magnet:?xt=urn:btih:${H}&tr=udp://t:1`
  it('uses the hint when the hash is not in the library', () => {
    const play = vi.fn()
    playResolvedFromLibrary([], H, 2, undefined, play, { magnet, name: 'From search', kind: 'audio' })
    const [r, f] = play.mock.calls[0]
    expect(r.magnetUri).toBe(magnet)
    expect(r.title).toBe('From search')
    expect(r.mediaKind).toBe('audio')
    expect(f).toBe(2)
  })
  it('prefers the library entry over the hint', () => {
    const play = vi.fn()
    playResolvedFromLibrary([{ infoHash: H, name: 'Lib', magnet: 'magnet:?xt=urn:btih:lib' }], H, undefined, undefined, play, { magnet, name: 'Hint' })
    expect(play.mock.calls[0][0].title).toBe('Lib')
    expect(play.mock.calls[0][0].magnetUri).toBe('magnet:?xt=urn:btih:lib')
  })
  it('falls back to a bare magnet without hint', () => {
    const play = vi.fn()
    playResolvedFromLibrary([], H, undefined, undefined, play)
    expect(play.mock.calls[0][0].magnetUri).toBe(`magnet:?xt=urn:btih:${H}`)
  })
})
