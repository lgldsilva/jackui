import type { SidecarSubtitle } from '../api/subtitles'

// Which sidecar subtitle to turn on by itself. A wrong one is shown, saved and
// sent to the TV, while with none the user picks by hand: doubt picks nothing.

const split = (path = '') => path.split(/[\\/]/).filter(Boolean)
const stemOf = (path?: string) => (split(path).pop() ?? '').replace(/\.[^.]+$/, '').toLowerCase()
const folderOf = (path?: string) => split(path).slice(0, -1).join('/')

// The subtitle's name without format and language. "forced" or "sdh" stay: that
// is another subtitle, not another format of the same one.
const LANGUAGE = /[ ._-](?:pt[-_]?br|pt[-_]?pt|pt|por|portuguese)(?=$|[ ._-](?:forced|sdh|cc)$)/
const titleOf = (sidecar?: string) => stemOf(sidecar).replace(LANGUAGE, '')

// 1920x1080 and 5.1x264 look like 1x02 but are a picture size and a codec.
const EPISODE = /(?:^|[^a-z0-9])[st](\d{1,3})[ ._-]*e(\d{1,4})|(?:^|\D)(\d{1,2})x(?!26[45])(\d{2,3})(?!\d)/i

function episodeOf(path?: string): string | null {
  const m = EPISODE.exec(stemOf(path))
  return m && `${Number(m[1] ?? m[3])}:${Number(m[2] ?? m[4])}`
}

// Local sidecars come without their folder: the server only lists the video's.
// A subtitle folder next to the video counts as the video's own.
const beside = (sidecar: string, video: string) => !sidecar.includes('/')
  || folderOf(sidecar).replace(/(?:^|\/)(?:subs?|subtitles?|legendas?)$/i, '') === folderOf(video)

// Named after the video up to what only the video's name has: Serie.S01E02.srt
// for Serie.S01E02.1080p.mkv, but not for the double Serie.S01E02-E03.mkv.
const MORE_EPISODES = /^[ ._[(-]+(?:(?:[st]\d{1,3}[ ._-]?)?e\d|\d{1,2}x\d)|^ ?- ?\d{1,3}(?![\dp])/

function shortName(sidecar: string, video: string): boolean {
  const title = titleOf(sidecar)
  const stem = stemOf(video)
  if (episodeOf(sidecar) === null || !stem.startsWith(title)) return false
  const rest = stem.slice(title.length)
  return /^[ ._[(-]/.test(rest) && !MORE_EPISODES.test(rest)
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
  const [mine, theirs] = [episodeOf(video), episodeOf(portuguese[0]?.path)]
  const best = near.find(s => titleOf(s.path) === stemOf(video))
    ?? (mine && theirs && mine !== theirs ? near.find(s => shortName(s.path, video)) : portuguese[0])
  if (!best) return undefined
  return portuguese.find(s => (s.format === 'srt' || s.format === 'vtt')
    && folderOf(s.path) === folderOf(best.path) && titleOf(s.path) === titleOf(best.path))
}
