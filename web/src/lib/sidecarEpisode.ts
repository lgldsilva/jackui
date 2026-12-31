import type { SidecarSubtitle } from '../api/subtitles'

// Which sidecar subtitle to turn on by itself. A wrong one is shown, saved and
// sent to the TV, while with none the user picks by hand: doubt picks nothing.

const split = (path = '') => path.split(/[\\/]/).filter(Boolean)
const stemOf = (path?: string) => (split(path).pop() ?? '').replace(/\.[^.]+$/, '').toLowerCase()
const folderOf = (path?: string) => split(path).slice(0, -1).join('/')

// The subtitle's name without format and language. "forced" or "sdh" stay: that
// is another subtitle, not another format of the same one.
const LANGUAGE = /[ ._-](?:pt[-_]?br|pt[-_]?pt|pt|por|portuguese)(?=$|[ ._-](?:forced|for[çc]ada|sdh|cc)$)/
const titleOf = (sidecar?: string) => stemOf(sidecar).replace(LANGUAGE, '')

export function isForcedSidecar(path: string): boolean {
  return /(?:^|[^\p{L}\p{N}])(?:forced|for[çc]ada)(?![\p{L}\p{N}])/u.test(stemOf(path).normalize())
}

// 1920x1080 and 5.1x264 look like 1x02 but are a picture size and a codec.
const EPISODE_MARKS = [
  /(?:^|[^a-z0-9])[st](\d{1,3})[ ._-]*e(\d{1,4})/i,
  /(?:^|\D)(\d{1,2})x(?!26[45])(\d{2,3})(?!\d)/i,
]

function markOf(path?: string): RegExpExecArray | null {
  const stem = stemOf(path)
  return EPISODE_MARKS.map(mark => mark.exec(stem)).find(Boolean) ?? null
}

function episodeOf(path?: string): string | null {
  const m = markOf(path)
  return m && `${Number(m[1])}:${Number(m[2])}`
}

// What follows the first episode of a double one: "-E03", " S01E03", ".1x03",
// "-03". "- 4K" and "- 10bit" are the quality.
const NEXT_EPISODE = [
  /^[ ._[(-]*(?:[st]\d{1,3}[ ._-]?)?e\d/,
  /^[ ._[(-]+\d{1,2}x\d/,
  /^ ?- ?\d{1,3}(?![a-z\d])/,
]
const continues = (rest: string) => NEXT_EPISODE.some(mark => mark.test(rest))

function isDouble(path?: string): boolean {
  const m = markOf(path)
  return m !== null && continues(stemOf(path).slice(m.index + m[0].length))
}

// Local sidecars come without their folder: the server only lists the video's.
// A subtitle folder next to the video counts as the video's own.
const beside = (sidecar: string, video: string) => !sidecar.includes('/')
  || folderOf(sidecar).replace(/(?:^|\/)(?:subs?|subtitles?|legendas?)$/i, '') === folderOf(video)

// Named after the video up to what only the video's name has: Serie.S01E02.srt
// for Serie.S01E02.1080p.mkv, but not for the double Serie.S01E02-E03.mkv.
function shortName(sidecar: string, video: string): boolean {
  const title = titleOf(sidecar)
  const stem = stemOf(video)
  if (episodeOf(sidecar) === null || !stem.startsWith(title)) return false
  const rest = stem.slice(title.length)
  return /^[ ._[(-]/.test(rest) && !continues(rest)
}

// With no subtitle of exactly the video's name.
function secondChoice(portuguese: readonly SidecarSubtitle[], near: readonly SidecarSubtitle[], video: string) {
  const first = portuguese[0]
  const [mine, theirs] = [episodeOf(video), episodeOf(first?.path)]
  if (!mine || !theirs) return first
  // Half of a double episode has no lines for the rest of it.
  if (isDouble(video)) {
    return near.find(s => isDouble(s.path) && episodeOf(s.path) === mine && !isForcedSidecar(s.path))
  }
  return mine === theirs ? first : near.find(s => shortName(s.path, video))
}

// The server's first Portuguese subtitle is its best guess for this video. It
// is left only for one with exactly the video's name or, when its own name
// states another episode, for a shorter form of that name, else for none.
// In a format the player and the TV cannot use, only the same subtitle in
// another format replaces it: the next in the list is usually another video's.
export function pickSidecar(
  list: readonly SidecarSubtitle[] | null | undefined, video: string,
): SidecarSubtitle | undefined {
  const portuguese = (list ?? []).filter(s => /^(pt|por)/i.test(s.language || ''))
  const near = portuguese.filter(s => beside(s.path ?? '', video))
  const best = near.find(s => titleOf(s.path) === stemOf(video))
    ?? secondChoice(portuguese, near, video)
  if (!best) return undefined
  return portuguese.find(s => (s.format === 'srt' || s.format === 'vtt')
    && folderOf(s.path) === folderOf(best.path) && titleOf(s.path) === titleOf(best.path))
}
