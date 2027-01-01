// Pure helpers + types for PlayerProvider, extracted verbatim so the provider
// file stays lean. NO React here — only pure functions and type aliases used by
// the provider (playlist item mapping, URL query parsing, deep-link resolution,
// repeat-mode cycling). Keeping them out of the provider avoids fattening the
// component that lives above the router.
import { SearchResult, PlaylistItem, libraryList } from '../../api/client'
import { syntheticResult } from '../../lib/playable'
import { isRevealHidden } from '../../lib/reveal'
import { shouldBlockHiddenDeepLink } from '../../lib/deepLinkGate'
import type { PlayHint } from '../../lib/cardNav'

export type RepeatMode = 'none' | 'one' | 'all'

export type PlaylistState = {
  readonly name: string
  readonly items: readonly PlaylistItem[]
  // The "order" — when shuffle is on, this is a permutation of [0..items.length-1].
  // When off, it's the identity sequence. The "position" cursor walks this array.
  readonly order: readonly number[]
  readonly position: number
}

export function playlistItemToResult(item: PlaylistItem): { result: SearchResult; fileIdx?: number } {
  const result: SearchResult = {
    title: item.title,
    tracker: '',
    categoryId: 0,
    category: '',
    size: 0,
    seeders: 0,
    leechers: 0,
    age: '',
    magnetUri: item.magnet,
    link: '',
    infoHash: item.infoHash,
    publishDate: '',
  }
  // Treat fileIndex === 0 as "unset" (column default in playlist_items is 0) so
  // the player falls back to the server's pickPrimaryFile. Side effect: legitimate
  // file-0 picks from the contents picker also go through pickPrimaryFile — for
  // most torrents that's still correct (file 0 is rarely the actual primary).
  return { result, fileIdx: item.fileIndex > 0 ? item.fileIndex : undefined }
}

// parsePositiveInt/Float read a URL query value as a positive number, returning
// undefined for missing/zero/NaN. Extracted so the URL→state effect doesn't carry
// the ternary+&& parsing inline (keeps its cognitive complexity under the gate).
export function parsePositiveInt(s: string | null): number | undefined {
  if (!s) return undefined
  const n = Number.parseInt(s, 10)
  return Number.isFinite(n) && n > 0 ? n : undefined
}
export function parsePositiveFloat(s: string | null): number | undefined {
  if (!s) return undefined
  const n = Number.parseFloat(s)
  return Number.isFinite(n) && n > 0 ? n : undefined
}

// parseFileIndex accepts 0 — the first file in a season pack. parsePositiveInt
// treats 0 as unset, which dropped `?f=0` from playHref / new-tab / reload.
export function parseFileIndex(s: string | null): number | undefined {
  if (!s) return undefined
  const n = Number.parseInt(s, 10)
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

// fileParam is the `?f=` value for a player file index (null = no param).
export function fileParam(idx: number | undefined): string | null {
  return idx === undefined || idx < 0 ? null : String(idx)
}

// urlFileSwitch decides URL→state for an UNCHANGED ?play: when only ?f moved
// (back/forward, edited link) to a valid index different from the last synced
// one, returns the file to switch to inside the open player; else undefined.
export function urlFileSwitch(
  hash: string | null,
  fParam: string | null,
  last: { readonly hash: string | null; readonly file: string | null },
): number | undefined {
  if (!hash || hash !== last.hash || fParam === last.file) return undefined
  return parseFileIndex(fParam)
}

// magnetMatchesHash reports whether `magnet` is a magnet link whose btih is
// `hash` (40-hex, case-insensitive). Guards the `?m=` deep-link hint: a link
// can't pair one info hash in `play` with a magnet for different content.
export function magnetMatchesHash(magnet: string, hash: string): boolean {
  if (!magnet.startsWith('magnet:?')) return false
  const params = new URLSearchParams(magnet.slice('magnet:?'.length))
  const want = `urn:btih:${hash.toLowerCase()}`
  return params.getAll('xt').some(xt => xt.toLowerCase() === want)
}

// Trackers a hint may carry. Anything else in a crafted `?m=` (xs/as/ws web
// sources, x.pe peers, odd tracker schemes) would make the SERVER fetch or dial
// attacker-chosen addresses on a single click, so the hint magnet is rebuilt
// from an allowlist instead of being passed through.
const HINT_TRACKER_RE = /^(https?|udp):\/\/[^\s]+$/i
const LOCAL_SUFFIX_RE = /(^|\.)(localhost|lan|local|internal|home\.arpa|intranet|corp)$/i
const IPV4_RE = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/

function isPrivateIPv4(a: number, b: number): boolean {
  return a === 0 || a === 10 || a === 127 || a >= 224
    || (a === 100 && b >= 64 && b <= 127) // CGNAT
    || (a === 169 && b === 254)
    || (a === 172 && b >= 16 && b <= 31)
    || (a === 192 && b === 168)
}

// isPublicTrackerHost: a tracker announce is a server-side GET/UDP packet, so a
// hint must not point it into the LAN. Only public IPv4 literals and names
// with an alphabetic TLD that isn't a local-only suffix pass; IPv6 literals and
// bare numeric hosts (e.g. 2130706433 = 127.0.0.1) are refused outright.
export function isPublicTrackerHost(host: string): boolean {
  const h = host.toLowerCase().replace(/\.$/, '')
  if (!h || h.startsWith('[') || LOCAL_SUFFIX_RE.test(h)) return false
  const v4 = IPV4_RE.exec(h)
  if (v4) {
    const o = v4.slice(1).map(Number)
    return o.every(n => n <= 255) && !isPrivateIPv4(o[0], o[1])
  }
  return /\.[a-z][a-z0-9-]*$/.test(h)
}

function trackerHost(tr: string): string | undefined {
  // udp:// isn't a "special" scheme, so parse it as http to get a hostname.
  try { return new URL(tr.replace(/^udp:/i, 'http:')).hostname } catch { return undefined }
}

// sanitizeHintMagnet keeps only xt (this hash), dn and http(s)/udp tr params.
export function sanitizeHintMagnet(magnet: string, hash: string): string | undefined {
  if (!magnetMatchesHash(magnet, hash)) return undefined
  const src = new URLSearchParams(magnet.slice('magnet:?'.length))
  const out = new URLSearchParams()
  out.append('xt', `urn:btih:${hash.toLowerCase()}`)
  const dn = src.get('dn')
  if (dn) out.append('dn', dn)
  for (const tr of src.getAll('tr')) {
    const host = HINT_TRACKER_RE.test(tr) ? trackerHost(tr) : undefined
    if (host && isPublicTrackerHost(host)) out.append('tr', tr)
  }
  return `magnet:?${out.toString()}`
}

// parsePlayHint validates the transient `m`/`n`/`k` deep-link params for `hash`.
// An `m` that doesn't match the hash is dropped; a matching one is sanitized (name/kind still apply).
export function parsePlayHint(hash: string, m: string | null, n: string | null, k: string | null): PlayHint {
  return {
    magnet: m ? sanitizeHintMagnet(m, hash) : undefined,
    name: n?.trim() || undefined,
    kind: k === 'audio' || k === 'video' ? k : undefined,
  }
}

// playResolvedFromLibrary picks the nicest metadata for `hash` from a library
// list (title/magnet + persisted kind) and plays it, falling back to a synthetic
// magnet when the hash isn't in the list.
export function playResolvedFromLibrary(
  list: { infoHash: string; name?: string; magnet?: string; kind?: string }[],
  hash: string,
  fIdx: number | undefined,
  initialSeek: number | undefined,
  play: (result: SearchResult, initialFileIndex?: number, initialSeek?: number, expand?: boolean) => void,
  hint: PlayHint = {},
): void {
  const entry = list.find(e => e.infoHash === hash)
  // Library first; else the deep-link hint (a "new tab" from a search result
  // carries the full magnet + name); else a bare magnet.
  const magnet = entry?.magnet || hint.magnet || `magnet:?xt=urn:btih:${hash}`
  const name = entry?.name || hint.name || hash
  // Carry the library entry's kind so a refresh of an audio deep-link opens the
  // audio UI (the title heuristic alone misjudged albums → opened video).
  const mk = entry?.kind === 'audio' || entry?.kind === 'video' ? entry.kind : hint.kind
  play(syntheticResult(hash, name, magnet, mk), fIdx, initialSeek)
}

// resolveDeepLinkPlay resolves a 40-hex info_hash from a ?play deep link and plays
// it. With the hidden curtain (easter egg) CLOSED it refuses to auto-play an item
// that lives ONLY behind the curtain — otherwise a ?play=<hidden-hash> URL (e.g.
// the one the player mirrored while the curtain was open, re-opened after a reload
// that reset the in-memory curtain) would silently reveal hidden content. Items
// visible without the curtain, and genuine non-library magnets (shared links),
// still play.
export function resolveDeepLinkPlay(
  hash: string,
  fIdx: number | undefined,
  initialSeek: number | undefined,
  play: (result: SearchResult, initialFileIndex?: number, initialSeek?: number, expand?: boolean) => void,
  hint: PlayHint = {},
): void {
  if (isRevealHidden()) {
    libraryList({ limit: 200 })
      .then(list => playResolvedFromLibrary(list, hash, fIdx, initialSeek, play, hint))
      .catch(() => playResolvedFromLibrary([], hash, fIdx, initialSeek, play, hint))
    return
  }
  Promise.all([
    libraryList({ limit: 200 }).catch(() => []),
    libraryList({ limit: 200, revealHidden: true }).catch(() => []),
  ]).then(([visible, revealed]) => {
    if (shouldBlockHiddenDeepLink(hash, visible, revealed)) return
    playResolvedFromLibrary(visible, hash, fIdx, initialSeek, play, hint)
  }).catch(() => {
    // Both lists already default to [] on failure, so this only catches a throw
    // in the gate/play callback — fail closed (don't auto-play) rather than
    // leave an unhandled rejection.
  })
}

export function nextRepeatMode(r: 'none' | 'all' | 'one'): 'none' | 'all' | 'one' {
  if (r === 'none') return 'all'
  if (r === 'all') return 'one'
  return 'none'
}

/** Minimal snapshot shape for URL→state restore (avoids circular imports). */
export type PlaylistSnapshotLike = {
  readonly name: string
  readonly items: readonly PlaylistItem[]
  readonly currentItemIndex: number
}

export type PlayUrlDeps = {
  readonly playSingle: (result: SearchResult, initialFileIndex?: number, initialSeek?: number, expand?: boolean) => void
  readonly playPlaylist: (name: string, items: PlaylistItem[], startIndex?: number, expand?: boolean) => void
  readonly close: () => void
  readonly hasCurrent: boolean
  readonly loadSnapshot: () => PlaylistSnapshotLike | null
  readonly isLocalHash: (h: string) => boolean
  readonly parseLocalHash: (h: string) => { path: string } | null
  readonly setLastSynced: (h: string | null) => void
}

/** Cold-boot restore when the URL has no ?play (PWA start_url). Returns true if it started playback. */
export function tryBootRestorePlaylist(
  playHash: string | null,
  realHash: string | null,
  deps: Pick<PlayUrlDeps, 'hasCurrent' | 'loadSnapshot' | 'playPlaylist'>,
): boolean {
  if (playHash || realHash || deps.hasCurrent) return false
  const boot = deps.loadSnapshot()
  if (!boot || boot.items.length === 0) return false
  const idx = boot.currentItemIndex >= 0 && boot.currentItemIndex < boot.items.length
    ? boot.currentItemIndex
    : 0
  deps.playPlaylist(boot.name, [...boot.items], idx)
  return true
}

/** Empty ?play after router lag check: close active playback if the real URL also lacks play. */
export function handleClearedPlayUrl(
  realHash: string | null,
  deps: Pick<PlayUrlDeps, 'hasCurrent' | 'close' | 'setLastSynced'>,
): void {
  if (realHash) return // router lag — real location still has ?play
  // Minimized, it stays above the screens: opening another one is not closing it.
  if (document.querySelector('[data-mini-player]')) return
  if (deps.hasCurrent) deps.close()
  deps.setLastSynced(null)
}

/** Apply a non-empty ?play hash: snapshot playlist → local mount → torrent deep link. */
export function applyPlayHash(
  hash: string,
  fileUrlParam: string | null,
  timeUrlParam: string | null,
  deps: PlayUrlDeps,
  hint: PlayHint = {},
): void {
  const fIdx = parseFileIndex(fileUrlParam)
  const initialSeek = parsePositiveFloat(timeUrlParam)

  const snap = deps.loadSnapshot()
  const snapIdx = snap ? snap.items.findIndex(it => it.infoHash === hash) : -1
  // Prefer full playlist restore over single-item so prev/next survive reload.
  if (snap && snapIdx >= 0) {
    deps.setLastSynced(hash)
    deps.playPlaylist(snap.name, [...snap.items], snapIdx)
    return
  }

  if (deps.isLocalHash(hash)) {
    deps.setLastSynced(hash)
    const loc = deps.parseLocalHash(hash)
    const name = loc ? (loc.path.split('/').pop() || loc.path) : hash
    deps.playSingle(syntheticResult(hash, name, `magnet:?xt=urn:btih:${hash}`), fIdx, initialSeek, true)
    return
  }

  if (!/^[a-fA-F0-9]{40}$/.test(hash)) {
    deps.setLastSynced(null)
    return
  }
  deps.setLastSynced(hash)
  resolveDeepLinkPlay(hash, fIdx, initialSeek, deps.playSingle, hint)
}
