import type { SearchResult } from '../api/client'
import type { SeriesCatalog, SeriesEpisode } from '../api/tmdb'
import type { StreamFile } from '../api/stream-types'

function words(title: string): string {
  return title.normalize('NFKD').replaceAll(/\p{M}/gu, '').toLowerCase()
    .replaceAll(/[^\p{L}\p{N}]+/gu, ' ').trim()
}

export function episodeKey(ep: Pick<SeriesEpisode, 'season' | 'episode'>): string {
  return ep.season + ':' + ep.episode
}

const EPISODE = /(?:^| )(?:s(\d{1,3}) ?e(\d{1,3})|(\d{1,3})x(\d{1,3}))(?= |$)/
const PACK = /(?:^| )(?:s\d{1,3}|season \d{1,3}|temporada \d{1,3}|\d{1,3}a? temporada|complete|completa|pack)(?= |$)/
const EXTRA = /(?:^| )(?:samples?|trailers?|extras?|bonus|featurettes?|preview|outtakes?)(?: |$)/
const RANGE = /^(?:(?:to|a) )?e?\d{1,3}(?: |$)/
const SEASON = /^(?:season |temporada |s)(\d{1,3})(?: |$)/
const SEASON_RANGE = /^s(\d{1,3}) s(\d{1,3})(?: |$)/
// Expand S01-03 before words() loses the dash. Require a second S for three
// digits (e.g. 720 could be a resolution), and exclude dates like S01-03-2024.
const SHORT_RANGE = /((?:^|[^\p{L}\p{N}])s\d{1,3})[-–—](\d{1,2})(?![\p{L}\p{N}]|[ ._-]\d{1,4}(?:\b|_))/iu

// Remove the whole series name before identifying releases and extras.
// "Extras" and "The Pack" are also legitimate show titles.
function afterTitle(catalog: SeriesCatalog, text: string): string | undefined {
  const names = [words(catalog.title), words(catalog.originalTitle)].sort((a, b) => b.length - a.length)
  const name = names.find(n => n && (text === n || text.startsWith(n + ' ')))
  if (!name) return undefined
  const suffix = text.slice(name.length).trim()
  if (catalog.year && suffix.startsWith(catalog.year + ' ')) return suffix.slice(5)
  return suffix
}

function multiple(tail: string) {
  return RANGE.test(tail) || EPISODE.test(tail) || PACK.test(tail)
}

function explicitEpisode(text: string) {
  const m = EPISODE.exec(text)
  if (m?.index !== 0 || multiple(text.slice(m[0].length).trim())) return
  return episodeKey({ season: Number(m[1] ?? m[3]), episode: Number(m[2] ?? m[4]) })
}

// Only a positively identified single episode may use the worker's auto-pick.
// Packs and ranges always need an actual file list before they can be queued.
export function matchRelease(catalog: SeriesCatalog, result: SearchResult) {
  const label = afterTitle(catalog, words(result.title))
  if (!label || result.mediaKind === 'audio' || EXTRA.test(label)) return null
  const single = explicitEpisode(label)
  if (single) return { single }
  if (PACK.exec(label)?.index === 0 || EPISODE.exec(label)?.index === 0) return { single: '' }
  return null
}

// Explicit Season 1/Episode 02 layouts. Bare file numbers can also be
// absolute episode numbers or sort positions, so never guess from those.
function folderEpisode(folder: string, name: string) {
  if (SEASON_RANGE.test(folder)) return
  const season = SEASON.exec(folder)
  const episode = /^(?:e|ep ?|episode |episodio )(\d{1,3})(?: |$)/.exec(name)
  if (!season || !episode || multiple(name.slice(episode[0].length))) return
  return episodeKey({ season: Number(season[1]), episode: Number(episode[1]) })
}

function validFolder(folder: string, key: string) {
  if (!folder) return true
  if (EXTRA.test(folder)) return false
  const range = SEASON_RANGE.exec(folder)
  if (range) {
    const n = Number(key.split(':', 1)[0])
    return Number(range[1]) <= n && n <= Number(range[2])
  }
  const season = SEASON.exec(folder)
  return season ? key.startsWith(Number(season[1]) + ':') : PACK.exec(folder)?.index === 0
}

export function matchFile(catalog: SeriesCatalog, file: StreamFile): string | undefined {
  if (!file.isVideo || file.size <= 0) return
  const parts = file.path.split(/[\\/]/)
  const base = words(parts.pop()!)
  const name = afterTitle(catalog, base) ?? base
  if (EXTRA.test(name)) return
  const folders = parts.map((part, i) => {
    const folder = words(part.replace(SHORT_RANGE, '$1-S$2'))
    if (i > 0 && EXTRA.test(folder)) return folder
    return afterTitle(catalog, folder) ?? folder
  })
  const key = explicitEpisode(name) || folderEpisode(folders.at(-1) ?? '', name)
  if (key && folders.every(folder => validFolder(folder, key))) return key
}
