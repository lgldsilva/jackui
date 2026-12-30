import type { SidecarSubtitle } from '../api/subtitles'

// Which video a sidecar subtitle belongs to, for the automatic pick only: a
// wrong guess is shown, saved and sent to the TV.

const split = (path: string) => path.split(/[\\/]/).filter(Boolean)
const stemOf = (path: string) => (split(path).pop() ?? '').replace(/\.[^.]+$/, '').toLowerCase()
const folderOf = (path: string) => split(path).slice(0, -1).join('/')

// 1920x1080 and 5.1x264 look like 1x02 but are a picture size and a codec.
const EPISODE = /(?<![a-z0-9])[st](\d{1,3})[ ._-]*e(\d{1,4})|(?<!\d)(\d{1,2})x(?!26[45])(\d{2,3})(?!\d)/i

function episodeIn(segments: readonly string[]): string | null {
  for (const segment of [...segments].reverse()) { // the file name outranks its folders
    const m = EPISODE.exec(segment)
    if (m) return `${Number(m[1] ?? m[3])}:${Number(m[2] ?? m[4])}`
  }
  return null
}

function named(segment: string, stem: string): boolean {
  const name = segment.toLowerCase()
  // "Film 2" is not a subtitle of "Film".
  return stem !== '' && name.startsWith(stem) && !/^(?:\p{L}|[ ._-]*\p{N})/u.test(name.slice(stem.length))
}

// The sidecar's path and a video's, without the folders both sit in: those
// (Serie.S01E01-E10/) say nothing about either.
function apart(sidecar: string, video: string): [string[], string[]] {
  let a = split(sidecar)
  let b = split(video)
  if (a.length === 1) b = b.slice(-1) // local sidecars come without their folder
  while (a.length > 1 && b.length > 1 && a[0] === b[0]) { a = a.slice(1); b = b.slice(1) }
  return [a, b]
}

// The videos whose name the sidecar (or a folder of its own) starts with, the
// longest name winning; the one in the sidecar's own folder settles a tie.
function owners(sidecar: string, videos: readonly string[]): string[] {
  const matches = videos.filter(v => apart(sidecar, v)[0].some(s => named(s, stemOf(v))))
  const longest = Math.max(0, ...matches.map(v => stemOf(v).length))
  const best = matches.filter(v => stemOf(v).length === longest)
  const beside = best.filter(v => folderOf(v) === folderOf(sidecar))
  return beside.length > 0 ? beside : best
}

// true or false when the names settle it, null when they do not.
export function sidecarFitsVideo(sidecar: string, video: string, videos: readonly string[]): boolean | null {
  const [a, b] = apart(sidecar, video)
  const theirName = episodeIn(a.slice(-1))
  const myName = episodeIn(b.slice(-1))
  if (theirName && myName) return theirName === myName
  const found = owners(sidecar, videos)
  if (found.length > 0 && !found.includes(video)) return false
  if (found.length === 1) return true
  const theirs = episodeIn(a)
  const mine = episodeIn(b)
  return mine && theirs ? mine === theirs : null
}

const LANGUAGE = /[ ._-](?:pt[-_]?br|pt[-_]?pt|pt|por|portuguese)$/

// The server lists its best guess first. When that one has a format the player
// and the TV cannot use, the next in the list is usually another episode's, so
// only the same subtitle or one proven to be this video's may replace it.
export function pickSidecar(
  list: readonly SidecarSubtitle[] | null | undefined, video: string, videos: readonly string[],
): SidecarSubtitle | undefined {
  const candidates = (list ?? [])
    .filter(s => /^(pt|por)/i.test(s.language || ''))
    .map(s => ({ s, fits: sidecarFitsVideo(s.path || '', video, videos) }))
    .filter(c => c.fits !== false)
  const name = (s: SidecarSubtitle) => `${folderOf(s.path || '')}/${stemOf(s.path || '').replace(LANGUAGE, '')}`
  const best = candidates[0]?.s
  return candidates.find(({ s, fits }) =>
    (s.format === 'srt' || s.format === 'vtt') && (s === best || fits === true || name(s) === name(best)))?.s
}
