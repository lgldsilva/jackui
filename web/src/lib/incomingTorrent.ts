// Pure parsing of torrents handed to the app from outside (paste, drop, magnet:
// links). Everything here is untrusted input: only a well-formed magnet, a bare
// info hash or an http(s) link comes out, and nothing is fetched.

export const MAX_INCOMING_CHARS = 256 * 1024
export const MAX_INCOMING_SOURCES = 50
const MAX_SOURCE_CHARS = 16 * 1024
const BASE32 = 'abcdefghijklmnopqrstuvwxyz234567'

export type Incoming = {
  readonly sources: readonly string[]
  // More than MAX_INCOMING_SOURCES were found; the rest was left out.
  readonly truncated: boolean
}

// hashToHex accepts the two spellings of a v1 info hash and returns lowercase hex.
function hashToHex(raw: string): string {
  const value = raw.toLowerCase()
  if (/^[0-9a-f]{40}$/.test(value)) return value
  if (!/^[a-z2-7]{32}$/.test(value)) return ''
  const bits = Array.from(value, ch => BASE32.indexOf(ch).toString(2).padStart(5, '0')).join('')
  return (bits.match(/.{4}/g) ?? []).map(n => Number.parseInt(n, 2).toString(16)).join('')
}

function magnetHash(magnet: string): string {
  for (const [key, value] of new URLSearchParams(magnet.slice('magnet:?'.length))) {
    if (!/^xt(\.\d+)?$/i.test(key)) continue
    const hash = hashToHex(/^urn:btih:(.*)$/i.exec(value)?.[1] ?? '')
    if (hash) return hash
  }
  return ''
}

function safeDecode(value: string): string {
  try { return decodeURIComponent(value) } catch { return value }
}

// parseMagnet returns the usable magnet, or null when `value` is not one with a
// v1 info hash (the server and the queue key everything by it).
export function parseMagnet(value: unknown): string | null {
  if (typeof value !== 'string' || value.length > MAX_SOURCE_CHARS) return null
  let text = value.trim()
  if (/^magnet%3a/i.test(text)) text = safeDecode(text)
  if (!/^magnet:\?/i.test(text)) return null
  const magnet = `magnet:${text.slice('magnet:'.length).replaceAll(' ', '%20')}`
  return !/\s/.test(magnet) && magnetHash(magnet) ? magnet : null
}

function parseHttp(token: string, anyHttp: boolean): string | null {
  if (!/^https?:\/\//i.test(token) || token.length > MAX_SOURCE_CHARS) return null
  let url: URL
  try { url = new URL(token) } catch { return null }
  const names = [url.pathname, ...url.searchParams.values()]
  return anyHttp || names.some(n => n.toLowerCase().endsWith('.torrent')) ? url.href : null
}

function parseHash(token: string): string | null {
  const hash = hashToHex(token)
  return hash ? `magnet:?xt=urn:btih:${hash}` : null
}

// parseSource reads ONE entry (a line of the add dialog); any http link counts.
export function parseSource(entry: string): string | null {
  const token = entry.trim()
  return parseMagnet(token) ?? parseHttp(token, true) ?? parseHash(token)
}

const unquote = (token: string) => token.replace(/^[<("'`[]+/, '').replace(/[>)"'`\],;.]+$/, '')

function parseLine(line: string, anyHttp: boolean): (string | null)[] {
  const tokens = line.split(/\s+/).filter(Boolean)
  // A lone 32-letter word or a commit id in a sentence is not a torrent.
  const onlyHashes = tokens.every(token => hashToHex(token))
  const read = (token: string) => parseMagnet(token) ?? parseHttp(token, anyHttp)
  return tokens.map(token => (onlyHashes ? parseHash(token) : read(token) ?? read(unquote(token))))
}

function collect(found: Iterable<string | null>): Incoming {
  const unique = new Map<string, string>()
  for (const source of found) {
    if (!source) continue
    const key = source.startsWith('magnet:') ? magnetHash(source) : source
    if (!unique.has(key)) unique.set(key, source)
  }
  const sources = [...unique.values()]
  return { sources: sources.slice(0, MAX_INCOMING_SOURCES), truncated: sources.length > MAX_INCOMING_SOURCES }
}

function scan(text: string, anyHttp = false): (string | null)[] {
  if (text.length > MAX_INCOMING_CHARS) return []
  return text.split(/\r?\n/).flatMap(line => parseLine(line, anyHttp))
}

// parseIncomingText finds magnets, .torrent links and bare info hashes in free text.
export function parseIncomingText(text: string): Incoming {
  return collect(scan(text))
}

function anchorLinks(html: string): string {
  if (!html || html.length > MAX_INCOMING_CHARS) return ''
  // DOMParser documents are inert: no script runs and nothing is loaded.
  const doc = new DOMParser().parseFromString(html, 'text/html')
  return Array.from(doc.querySelectorAll('a[href]'), a => a.getAttribute('href') ?? '').join('\n')
}

// parseDrop reads every flavour a browser attaches to a dragged link or
// selection. A link dragged on its own is accepted whatever it looks like
// (indexer links carry no .torrent suffix); links inside a selection are not.
export function parseDrop(data: Pick<DataTransfer, 'getData'>, hasFiles = false): Incoming {
  const uris = data.getData('text/uri-list').split(/\r?\n/).filter(line => !line.startsWith('#')).join('\n')
  const plain = data.getData('text/plain')
  const onlyLinks = plain.split(/\s+/).filter(Boolean).every(token => /^https?:\/\//i.test(token))
  return collect([
    ...scan(uris, !hasFiles),
    ...scan(anchorLinks(data.getData('text/html'))),
    ...scan(plain, !hasFiles && onlyLinks),
  ])
}

// sourceLabel names a source before its metadata arrives. A link shows only its
// host: the query of an indexer link carries the API key.
export function sourceLabel(source: string): string {
  if (/^https?:\/\//i.test(source)) {
    try { return new URL(source).host } catch { return source }
  }
  const name = /[?&]dn=([^&]+)/i.exec(source)?.[1]
  return name ? safeDecode(name.replaceAll('+', ' ')) : `Magnet (hash: ${magnetHash(source) || '?'})`
}

export const sourceHash = (source: string): string | undefined => magnetHash(source) || undefined
