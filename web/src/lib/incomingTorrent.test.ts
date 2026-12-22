import { describe, expect, it } from 'vitest'
import {
  MAX_INCOMING_CHARS, MAX_INCOMING_SOURCES, parseDrop, parseIncomingText, parseMagnet, parseSource, sourceHash, sourceLabel,
} from './incomingTorrent'

const HEX = '0123456789abcdef0123456789abcdef01234567'
const B32 = 'AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH' // same hash, base32
const M = `magnet:?xt=urn:btih:${HEX}`
const TORRENT = 'https://example.com/files/a.torrent'

const drop = (data: Record<string, string>) => ({ getData: (type: string) => data[type] ?? '' })

describe('parseMagnet', () => {
  it.each([
    ['plain', `  ${M}&dn=A%20B  `, `${M}&dn=A%20B`],
    ['upper-case scheme and hash', `MAGNET:?xt=urn:btih:${HEX.toUpperCase()}`, `magnet:?xt=urn:btih:${HEX.toUpperCase()}`],
    ['percent-encoded topic', `magnet:?xt=urn%3Abtih%3A${HEX}`, `magnet:?xt=urn%3Abtih%3A${HEX}`],
    ['wholly encoded', encodeURIComponent(M), M],
    ['numbered topic after another one', `magnet:?xt.1=urn:sha1:X&xt.2=urn:btih:${B32}`, `magnet:?xt.1=urn:sha1:X&xt.2=urn:btih:${B32}`],
    ['raw spaces', `${M}&dn=A B`, `${M}&dn=A%20B`],
  ])('accepts %s', (_name, input, want) => expect(parseMagnet(input)).toBe(want))

  it.each([
    null, undefined, 5, '', 'magnet:', 'magnet:?dn=x', 'magnet:?xt=urn:btih:abc', `magnet:?xt=urn:btih:${HEX}0`,
    'magnet:?xt=urn:btih:local-abc', `javascript:alert(1)//${M}`, `https://evil.example/?u=${M}`, 'magnet%3A%E0%A4%A',
    `${M}&dn=a\nb`, `${M}&dn=${'x'.repeat(20_000)}`,
  ])('refuses %j', value => expect(parseMagnet(value)).toBeNull())
})

describe('parseIncomingText', () => {
  it('finds magnets and .torrent links inside mixed text and ignores the rest', () => {
    const text = `Look: "${M}", and (${TORRENT}).\nhttps://example.com/page not this one\nhttp://[bad.torrent`
    expect(parseIncomingText(text)).toEqual({ sources: [M, TORRENT], truncated: false })
  })

  it('takes a link whose file name is in the query', () => {
    const url = 'http://jackett:9117/dl/x/?file=Movie.torrent'
    expect(parseIncomingText(url).sources).toEqual([url])
  })

  it('turns bare hashes into magnets and drops duplicates across spellings', () => {
    expect(parseIncomingText(`${HEX}\n${B32}\n${HEX.toUpperCase()}\n${M}&dn=x`).sources).toEqual([M])
  })

  it('leaves a commit id in a sentence alone', () => {
    expect(parseIncomingText(`fixed in ${HEX} yesterday`).sources).toEqual([])
    expect(parseIncomingText('just some words').sources).toEqual([])
    expect(parseIncomingText('').sources).toEqual([])
  })

  it('caps the input size and the number of sources', () => {
    expect(parseIncomingText(`${M}\n${'x'.repeat(MAX_INCOMING_CHARS)}`).sources).toEqual([])
    const many = Array.from({ length: MAX_INCOMING_SOURCES + 5 }, (_, i) => `https://e.com/${i}.torrent`).join('\n')
    const out = parseIncomingText(many)
    expect(out.sources).toHaveLength(MAX_INCOMING_SOURCES)
    expect(out.truncated).toBe(true)
  })
})

describe('parseDrop', () => {
  const indexer = 'http://jackett:9117/dl/x/?id=1'

  it('accepts a dragged link whatever it looks like, once', () => {
    expect(parseDrop(drop({
      'text/uri-list': `# comment\r\n${indexer}`, 'text/plain': indexer, 'text/html': `<a href="${indexer}">x</a>`,
    })).sources).toEqual([indexer])
    expect(parseDrop(drop({ 'text/plain': indexer })).sources).toEqual([indexer])
  })

  it('reads the links of an HTML selection, but only torrents', () => {
    const html = `<p>x<a href="${M}">one</a><a href="${TORRENT}">two</a><a href="https://example.com/">site</a><a>none</a></p>`
    expect(parseDrop(drop({ 'text/html': html, 'text/plain': 'one two site' })).sources).toEqual([M, TORRENT])
  })

  it('does not take the page link that comes with a dragged picture', () => {
    expect(parseDrop(drop({ 'text/uri-list': 'https://example.com/a.png' }), true).sources).toEqual([])
  })

  it('ignores oversized HTML', () => {
    expect(parseDrop(drop({ 'text/html': `<a href="${M}">x</a>${' '.repeat(MAX_INCOMING_CHARS)}` })).sources).toEqual([])
  })
})

describe('labels', () => {
  it('reads one entry of the dialog', () => {
    expect(parseSource(` ${HEX} `)).toBe(M)
    expect(parseSource('https://example.com/dl/1')).toBe('https://example.com/dl/1')
    expect(parseSource('nonsense')).toBeNull()
  })

  it('names a source without throwing or showing an API key', () => {
    expect(sourceLabel(`${M}&dn=My+Movie%202`)).toBe('My Movie 2')
    expect(sourceLabel(`${M}&dn=100%`)).toBe('100%')
    expect(sourceLabel(M)).toContain(HEX)
    expect(sourceLabel('junk')).toContain('?')
    expect(sourceLabel('http://jackett:9117/dl/?apikey=secret')).toBe('jackett:9117')
    expect(sourceLabel('http://[')).toBe('http://[')
    expect(sourceHash(`magnet:?xt=urn:btih:${B32}`)).toBe(HEX)
    expect(sourceHash('junk')).toBeUndefined()
  })
})
