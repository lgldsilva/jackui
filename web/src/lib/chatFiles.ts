import type { ChatIntent } from '../api/chat'
import type { StreamFile } from '../api/client'
import { effectiveSeason } from './chat'
import { extractSeasonEpisodes, extractSeasons, loneEpisodes } from './chatEpisodes'
import { classifyExtra, extractTitlePart, extractYears, normalizeText } from './chatMatch'

export type FileIntent = Pick<ChatIntent, 'kind' | 'title' | 'aliases' | 'year' | 'season' | 'episode'> & {
  // The search itself could not tell that the result is this title.
  readonly doubtful?: boolean
}
type File = Pick<StreamFile, 'index' | 'path' | 'isVideo'>
type Match = { indices: Set<number>; reason?: 'missing' | 'ambiguous' | 'doubtful' }
type Entry = { index: number; stem: string; folders: string[]; video: boolean }
type Episode = { season: number; numbers: number[] }
const subtitles = new Set(['srt', 'vtt', 'ass', 'ssa', 'sub', 'smi', 'sup', 'idx'])
const subFolders = new Set(['sub', 'subs', 'subtitle', 'subtitles', 'legenda', 'legendas'])
const labels = new Set([
  'en', 'eng', 'english', 'pt', 'br', 'ptbr', 'por', 'portuguese', 'portugues', 'brazilian',
  'es', 'spa', 'spanish', 'fr', 'fre', 'fra', 'de', 'deu', 'it', 'ita', 'forced', 'sdh', 'cc',
])

function entryOf(file: File, titles: string[]): Entry | null {
  const path = file.path.replaceAll('\\', '/')
  const dot = path.lastIndexOf('.')
  if (!file.isVideo && !subtitles.has(path.slice(dot + 1).toLowerCase())) return null
  const base = dot > path.lastIndexOf('/') ? path.slice(0, dot) : path
  // Only exempt the title itself: "Trailer Park Boys" can still have a trailer or sample.
  const rest = titles.reduce((text, title) => text.replaceAll(` ${normalizeText(title)} `, ' '), ` ${normalizeText(base)} `)
  if (classifyExtra(rest, []) !== 'none') return null
  const folders = base.split('/')
  const stem = folders.pop()!
  return { index: file.index, stem, folders, video: file.isVideo }
}

function titlePart(name: string, title: string) {
  return normalizeText(extractTitlePart(name, extractYears(title).map(String)))
}

function titleMatches(part: string, titles: string[]) {
  return titles.some(title => titlePart(part, title) === normalizeText(title))
}

function subtitleFolder(part: string) {
  return subFolders.has(normalizeText(part)) || isLabel(part)
}

function yearsOf(parts: string[], titles: string[]) {
  const years = parts.flatMap(part => {
    const title = titles.find(t => titlePart(part, t) === normalizeText(t))
    return extractYears(part, title ? extractYears(title) : [])
  })
  return new Set(years)
}

function movieMatches(entry: Entry, year: number, titles: string[]) {
  const { stem, folders } = entry
  if ([...folders, stem].some(part => extractSeasons(part).all.size || loneEpisodes(part)?.sure.length)) return false
  const years = yearsOf([...folders, stem], titles)
  if (years.size > 1 || (year && years.size && !years.has(year))) return false
  if (folders.some(f => !subtitleFolder(f) && !titleMatches(f, titles))) return false
  if (titleMatches(stem, titles)) return true
  if (entry.video) return false
  if (isLabel(stem)) return folders.some(f => titleMatches(f, titles))
  return titles.some(title => {
    const name = titlePart(stem, title)
    const prefix = normalizeText(title) + ' '
    return name.startsWith(prefix) && isLabel(name.slice(prefix.length))
  })
}

function isLabel(name: string) {
  return normalizeText(name).split(' ').every(word => labels.has(word))
}

function movies(entries: Entry[], intent: FileIntent, titles: string[]): Match {
  const videos = entries.filter(entry => entry.video)
  if (videos.length > 1) return empty('ambiguous')
  if (!videos.length || !movieMatches(videos[0], intent.year, titles)) return empty('missing')
  const [year = intent.year] = yearsOf([...videos[0].folders, videos[0].stem], titles)
  const indices = new Set([videos[0].index])
  for (const entry of entries) {
    if (!entry.video && movieMatches(entry, year, titles)) indices.add(entry.index)
  }
  return { indices }
}

// "2x03-04": the second half of a double is only the next number, glued to the first.
const SPLIT_DOUBLE_RE = /\dx\d{1,3}-(\d{1,3})(?![a-z0-9]|\.\d)/i

function readEpisode(name: string, season: number): Episode | null {
  const pairs = extractSeasonEpisodes(name)
  if (pairs.length) {
    if (pairs.some(p => p.season !== pairs[0].season)) return null
    const numbers = pairs.map(p => p.episode)
    const [, next] = SPLIT_DOUBLE_RE.exec(name) ?? []
    if (numbers.length === 1 && Number(next) === numbers[0] + 1) numbers.push(Number(next))
    return { season: pairs[0].season, numbers }
  }
  const lone = loneEpisodes(name)
  if (!season || !lone?.sure.length) return null
  if (lone.last === lone.first + 1) return { season, numbers: [lone.first, lone.last] }
  if (lone.last !== lone.first) return null
  return { season, numbers: lone.sure }
}

function episodeTitle(part: string, season: number, titles: string[]) {
  if (!normalizeText(extractTitlePart(part)) || titleMatches(part, titles)) return true
  // A lone E03 only identifies the episode when the path supplies its season.
  return !normalizeText(extractTitlePart(`S${season}${part}`))
}

function seasonOf({ stem, folders }: Entry) {
  const seasons = extractSeasons(stem).all
  if (seasons.size > 1) return null
  const parents = folders.map(f => extractSeasons(f).all).filter(set => set.size)
  const [season] = seasons.size ? seasons : parents.find(set => set.size === 1) ?? []
  if (!season || parents.some(set => !set.has(season))) return null
  return season
}

function episodeOf(entry: Entry): Episode | null {
  const { stem, folders, video } = entry
  const season = seasonOf(entry)
  if (!season) return null
  let found = readEpisode(stem, season)
  // A folder may label a language-only subtitle, never an unnamed video.
  if (!found && (video || !isLabel(stem))) return null
  for (const folder of folders) {
    const mark = readEpisode(folder, season)
    if (!mark) continue
    if (found && !holds(mark, found)) return null
    found ??= mark
  }
  return found
}

function sameEpisodes(a: Episode, b: Episode) {
  return a.season === b.season && a.numbers.join(',') === b.numbers.join(',')
}

function holds(outer: Episode, inner: Episode) {
  return outer.season === inner.season && inner.numbers.every(n => outer.numbers.includes(n))
}

function wanted(mark: Episode, intent: FileIntent) {
  if (mark.season !== intent.season) return false
  // E00 is a special or a recap, not part of the season itself.
  return intent.episode ? mark.numbers.includes(intent.episode) : mark.numbers.some(n => n > 0)
}

type Show = { intent: FileIntent; titles: string[]; releaseMatches: boolean }
type Candidate = { index: number; episode: Episode; named: boolean; years: Set<number> }

// A pack of several seasons names a range of years, which must hold the premiere.
function yearsFit(part: string, titles: string[], premiere: number, season: number) {
  const years = [...yearsOf([part], titles)]
  if (!premiere || !years.length || years.includes(premiere)) return true
  // Later seasons can carry their own broadcast year, but never predate the series.
  return season > 1 && Math.min(...years) > premiere
}

function shortTitle(part: string, titles: string[]) {
  const short = normalizeText(extractTitlePart(part)) + ' '
  return titles.some(title => normalizeText(title).startsWith(short))
}

function identifyEpisode(entry: Entry, episode: Episode, show: Show): Candidate | null {
  const { titles, intent, releaseMatches } = show
  const parts = [...entry.folders, entry.stem]
  const relevant = entry.video ? parts : parts.filter(part => !subtitleFolder(part))
  const ownName = titleMatches(entry.stem, titles)
  if (!relevant.every(part => episodeTitle(part, episode.season, titles) || (ownName && shortTitle(part, titles)))) return null
  const named = parts.some(part => titleMatches(part, titles))
  if (!releaseMatches && !named) return null
  if (!parts.every(part => yearsFit(part, titles, intent.year, episode.season))) return null
  return { index: entry.index, episode, named, years: yearsOf(parts, titles) }
}

function matchesVideo(sub: Candidate, video: Candidate | undefined, competing: Set<number>) {
  if (!video || !sameEpisodes(video.episode, sub.episode)) return false
  if (!sub.named && sub.episode.numbers.some(n => competing.has(n))) return false
  return !video.years.size || [...sub.years].every(year => video.years.has(year))
}

function episodeCandidates(entries: Entry[], show: Show) {
  const videos: Candidate[] = []
  const subs: Candidate[] = []
  const competing = new Set<number>()
  for (const entry of entries) {
    const episode = episodeOf(entry)
    if (!episode || !wanted(episode, show.intent)) continue
    const candidate = identifyEpisode(entry, episode, show)
    if (candidate) {
      const list = entry.video ? videos : subs
      list.push(candidate)
    } else if (entry.video) {
      episode.numbers.forEach(n => competing.add(n))
    }
  }
  return { videos, subs, competing }
}

function series(entries: Entry[], show: Show): Match {
  const { videos, subs, competing } = episodeCandidates(entries, show)
  if (!videos.length) return empty('missing')
  const indices = new Set<number>()
  const byNumber = new Map<number, Candidate>()
  for (const video of videos) {
    // Overlapping doubles are also two possible versions of the same episode.
    for (const n of video.episode.numbers) {
      if (byNumber.has(n) || (!video.named && competing.has(n))) return empty('ambiguous')
      byNumber.set(n, video)
    }
    indices.add(video.index)
  }
  for (const sub of subs) {
    if (matchesVideo(sub, byNumber.get(sub.episode.numbers[0]), competing)) indices.add(sub.index)
  }
  return { indices }
}

function empty(reason: Match['reason']): Match {
  return { indices: new Set(), reason }
}

export function pickChatFiles(files: readonly File[], intent: FileIntent, release?: string): Match {
  if (intent.doubtful) return empty('doubtful')
  const titles = [intent.title, ...intent.aliases].filter(title => normalizeText(title))
  if (!titles.length) return empty('missing')
  const entries = files.map(file => entryOf(file, titles)).filter((entry): entry is Entry => !!entry)
  const years = yearsOf(release ? [release] : [], titles)
  const season = effectiveSeason(intent)
  if (season) {
    if (release && !yearsFit(release, titles, intent.year, season)) return empty('missing')
    const releaseMatches = !release || titleMatches(release, titles)
    const year = intent.year || (season === 1 && years.size ? Math.min(...years) : 0)
    return series(entries, { intent: { ...intent, season, year }, titles, releaseMatches })
  }
  if (intent.kind !== 'movie') return empty('missing')
  if (intent.year && [...years].some(y => y !== intent.year)) return empty('missing')
  const [year = intent.year] = years
  return movies(entries, { ...intent, year }, titles)
}
