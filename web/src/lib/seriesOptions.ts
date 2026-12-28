import type { DownloadPriority } from '../api/downloads'
import type { SeriesCatalog } from '../api/tmdb'
import type { Picked } from '../components/DownloadDestinationPicker'

export type SeriesStart = 'now' | 'top' | 'paused'

// What the user chose for the whole show. Start, priority and seedAfter are
// for the download queue: a Drive destination has none of them.
export type SeriesOptions = {
  readonly dest: Picked
  readonly start: SeriesStart
  readonly priority: DownloadPriority
  readonly seedAfter: boolean
}

export const DEFAULT_OPTIONS: SeriesOptions = {
  dest: { destBase: '', destSubdir: '', drive: null, seed: false, node: '' },
  start: 'now', priority: 'normal', seedAfter: false,
}

const MAX_TITLE = 120

// A title as one folder name: no separators or control characters, and never
// a name that hides the folder or climbs out of it.
function folderName(title: string): string {
  const clean = title.replaceAll(/\p{Cc}/gu, '').replaceAll(/[/\\]+/g, '-').replace(/^[.\s]+/, '')
  return [...clean].slice(0, MAX_TITLE).join('').trim()
}

// seriesFolder is where a torrent's episodes go: the show, and the season when
// they are all from one (a torrent lands whole in a single folder).
export function seriesFolder(catalog: Pick<SeriesCatalog, 'id' | 'title' | 'year'>, seasons: Iterable<number>): string {
  const name = folderName(catalog.title) || `TMDB ${catalog.id}`
  const show = catalog.year ? `${name} (${catalog.year})` : name
  const [season, ...others] = new Set(seasons)
  return season === undefined || others.length ? show : `${show}/Season ${String(season).padStart(2, '0')}`
}
