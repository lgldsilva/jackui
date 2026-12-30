import type { SidecarSubtitle } from '../api/subtitles'

// Which sidecar subtitle to turn on by itself. A wrong one is shown, saved and
// sent to the TV, while with none the user picks by hand: doubt picks nothing.

const split = (path: string) => path.split(/[\\/]/).filter(Boolean)
const stemOf = (path: string) => (split(path).pop() ?? '').replace(/\.[^.]+$/, '').toLowerCase()
const folderOf = (path: string) => split(path).slice(0, -1).join('/')

const SUFFIX = /[ ._-](?:pt[-_]?br|pt[-_]?pt|pt|por|portuguese|forced|sdh|cc)$/

// The subtitle's name without its format, language and kind.
function titleOf(sidecar: string): string {
  let name = stemOf(sidecar)
  while (SUFFIX.test(name)) name = name.replace(SUFFIX, '')
  return name
}

// 1920x1080 and 5.1x264 look like 1x02 but are a picture size and a codec.
const EPISODE = /(?<![a-z0-9])[st](\d{1,3})[ ._-]*e(\d{1,4})|(?<!\d)(\d{1,2})x(?!26[45])(\d{2,3})(?!\d)/i

function episodeIn(segments: readonly string[]): string | null {
  for (const segment of [...segments].reverse()) { // the file name outranks its folders
    const m = EPISODE.exec(segment)
    if (m) return `${Number(m[1] ?? m[3])}:${Number(m[2] ?? m[4])}`
  }
  return null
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

// The videos the sidecar, or a folder of its own, is named after. Of several,
// the one beside it.
function owners(sidecar: string, videos: readonly string[]): string[] {
  const title = titleOf(sidecar)
  const found = videos.filter((v) => {
    const stem = stemOf(v)
    const folders = apart(sidecar, v)[0].slice(0, -1)
    return title === stem || folders.some(f => f.toLowerCase() === stem)
  })
  const beside = found.filter(v => folderOf(v) === folderOf(sidecar))
  return beside.length > 0 ? beside : found
}

// False when the names say the sidecar is another video's.
export function sidecarFitsVideo(sidecar: string, video: string, videos: readonly string[]): boolean {
  const [a, b] = apart(sidecar, video)
  const theirName = episodeIn(a.slice(-1))
  const myName = episodeIn(b.slice(-1))
  if (theirName && myName && theirName !== myName) return false
  const found = owners(sidecar, videos)
  if (found.length > 0) return found.includes(video)
  if (theirName && myName) return true
  const theirs = episodeIn(a)
  const mine = episodeIn(b)
  return !mine || !theirs || mine === theirs
}

// The server lists its best guess first. When that one has a format the player
// and the TV cannot use, only the same subtitle in another format may replace
// it: the next in the list is usually another video's.
export function pickSidecar(
  list: readonly SidecarSubtitle[] | null | undefined, video: string, videos: readonly string[],
): SidecarSubtitle | undefined {
  const candidates = (list ?? [])
    .filter(s => /^(pt|por)/i.test(s.language || '') && sidecarFitsVideo(s.path || '', video, videos))
  const name = (s: SidecarSubtitle) => `${folderOf(s.path || '')}/${titleOf(s.path || '')}`
  const best = candidates[0]
  return candidates.find(s =>
    (s.format === 'srt' || s.format === 'vtt') && (s === best || name(s) === name(best)))
}
