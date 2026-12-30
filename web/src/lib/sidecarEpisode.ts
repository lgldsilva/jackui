// Which video a sidecar subtitle belongs to, for the automatic pick only: a
// wrong guess is shown, saved and sent to the TV, so anything that names
// another episode is refused. What names none is accepted.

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
  return stem !== '' && name.startsWith(stem) && !/^[\p{L}\p{N}]/u.test(name.slice(stem.length))
}

// The videos whose name the sidecar (or its folder) starts with, the longest
// name winning; the one in the sidecar's own folder settles a tie.
function owners(sidecar: string, videos: readonly string[]): string[] {
  const segments = split(sidecar)
  const matches = videos.filter(v => segments.some(s => named(s, stemOf(v))))
  const longest = Math.max(0, ...matches.map(v => stemOf(v).length))
  const best = matches.filter(v => stemOf(v).length === longest)
  const beside = best.filter(v => folderOf(v) === folderOf(sidecar))
  return beside.length > 0 ? beside : best
}

export function sidecarFitsVideo(sidecar: string, video: string, videos: readonly string[]): boolean {
  const found = owners(sidecar, videos)
  if (found.length > 0) {
    if (!found.includes(video)) return false
    if (found.length === 1 && stemOf(video) !== '') return true
  }
  let a = split(sidecar)
  let b = split(video)
  if (a.length === 1) b = b.slice(-1) // local sidecars come without their folder
  // A folder both share (S01E01-E10/) says nothing about either.
  while (a.length > 1 && b.length > 1 && a[0] === b[0]) { a = a.slice(1); b = b.slice(1) }
  const mine = episodeIn(b)
  const theirs = episodeIn(a)
  return !mine || !theirs || mine === theirs
}
