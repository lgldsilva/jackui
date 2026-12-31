import { expect, it } from 'vitest'
import { pickChatFiles, type FileIntent } from './chatFiles'

const episode: FileIntent = { kind: 'tv', season: 2, episode: 3, title: 'Ruptura', aliases: ['Severance'], year: 2022 }
const movie: FileIntent = { kind: 'movie', season: 0, episode: 0, title: 'Duna', aliases: ['Dune'], year: 2021 }

function pick(paths: string[], intent = episode) {
  return pickChatFiles(paths.map((path, i) => ({ index: i + 8, path, isVideo: path.endsWith('.mkv') })), intent)
}

const pack = [
  'Severance.S02E02.mkv', 'Severance.S02E03.1080p.mkv', 'Ruptura.2x04.mkv', 'S01E03.mkv',
  'Subs/S02E03.pt-BR.srt', 'Subs/S02E02/en.ass', 'Legendas/Ruptura.2x04.vtt',
  'Extras/S02E03.mkv', 'Severance.S02E03.Sample.mkv', 'Subs/pt.srt', 'S02E03.nfo',
  'Legendas/Other.S02E03.srt', 'Subs/S01E03/Severance.S02E03.srt', 'sample/S02E03.srt',
  'Subs/S02E03/en.srt', 'Subs/S02E05.es.srt', 'S02E03-E04.pt.srt',
]

it('selects the requested episode and unambiguous subtitles, including episode folders', () => {
  expect(pick(pack).indices).toEqual(new Set([9, 12, 22]))
})

it('selects the requested season and only subtitles for videos in it', () => {
  expect(pick(pack, { ...episode, episode: 0 }).indices).toEqual(new Set([8, 9, 10, 12, 13, 14, 22]))
})

it.each(['S02E02-03', 'S02E02E03', 'S02E03-E04', '2x03-04', '2x03-04.1080p.WEB-DL', '2x02-03 720p'])('selects the double %s but no half subtitle', mark => {
  expect(pick([`${mark}.mkv`, 'S02E03.srt', `Subs/${mark}.pt.srt`]).indices).toEqual(new Set([8, 10]))
})

it('uses an explicit season directory for an episode without a season', () => {
  expect(pick(['Season 2/EP03.mkv', 'Season 2/Subs/EP03.srt', 'Season 1/EP03.mkv']).indices).toEqual(new Set([8, 9]))
})

it('matches a movie by its chosen title or original, never extras, trailers or samples', () => {
  const paths = ['Dune.2021.1080p.mkv', 'Extras/Dune.mkv', 'Sample.mkv', 'Duna.Trailer.mkv',
    'Subs/Dune.2021.pt-BR.srt', 'Dune.2021.1080p.en.ass', 'Other.srt', 'Dune.1984.srt', 'Dune.S01E01.srt',
    'Extras/Dune.2021.srt', 'Dune.2021.sample.srt', 'Dune.2021.txt']
  expect(pick(paths, movie).indices).toEqual(new Set([8, 12, 13]))
})

it.each([
  { paths: ['Dune.1984.mkv', 'Dune.2021.mkv'], intent: movie },
  { paths: ['S02E03.mkv', 'S02E03.720p.mkv'], intent: episode },
  { paths: ['S02E02-03.mkv', 'S02E03.mkv'], intent: { ...episode, episode: 0 } },
])('leaves competing candidates empty for $paths', ({ paths, intent }) => {
  expect(pick(paths, intent)).toEqual({ indices: new Set(), reason: 'ambiguous' })
})

it.each(['Other.S02E03.mkv', 'S02E04.mkv', 'Season 1/S02E03.mkv', 'E03.mkv', 'S02E03.srt', 'S01E03.S02E03.mkv'])(
  'does not guess an episode from %s', name => {
    expect(pick([name])).toEqual({ indices: new Set(), reason: 'missing' })
  },
)

it.each(['Another.mkv', 'Dune.1984.mkv', 'Dune.Part.Two.mkv', 'Dune.S02E03.mkv', 'Dune.Sample.mkv'])(
  'does not guess the movie from %s', name => {
    expect(pick([name], movie)).toEqual({ indices: new Set(), reason: 'missing' })
  },
)

it('never selects an unrelated episode even when files are reordered', () => {
  for (let n = 1; n <= 30; n++) {
    const paths = [`S02E${n}.mkv`, `Subs/S02E${n}.srt`, 'S02E03.mkv']
    if (n % 2) paths.reverse()
    expect(pick(paths).indices).toEqual(n === 3 ? new Set() : new Set([paths.indexOf('S02E03.mkv') + 8]))
  }
})

it('rejects folders identifying a different show, movie version or episode', () => {
  const paths = ['Ruptura.S02E03.mkv', 'Other/Subs/S02E03.en.srt', 'Other.S02/Subs/S02E03.srt',
    'Other/S02E03/pt.srt', 'Subs/S02E04/S02E03.srt']
  expect(pick(paths).indices).toEqual(new Set([8]))
  expect(pick(['Other/S02E03.mkv']).indices.size).toBe(0)
  expect(pick(['Dune.2021.mkv', 'Subs/Dune.1984/en.srt', 'Dune.1984/Dune.pt.srt'], movie).indices).toEqual(new Set([8]))
})

it('checks subtitle years against the video when no year was requested', () => {
  const paths = ['Dune.2021.mkv', 'Dune.1984.en.srt', 'Subs/Dune.2021/pt.srt']
  expect(pick(paths, { ...movie, year: 0 }).indices).toEqual(new Set([8, 10]))
})

it('reads E markers with an explicit season and rejects conflicting markers', () => {
  const paths = ['S02/E03.mkv', 'S02/Subs/E03.pt.srt', 'S02/E04.mkv', 'S02E04/E03.pt.srt']
  expect(pick(paths).indices).toEqual(new Set([8, 9]))
})

it('selects a double with the season in the folder, including the matching subtitle', () => {
  const paths = ['Season 2/EP02-03.mkv', 'Season 2/EP02-03.pt.srt', 'Season 2/EP02.srt']
  expect(pick(paths).indices).toEqual(new Set([8, 9]))
})

it('does not infer identity from a conflicting folder', () => {
  expect(pick(['Other.Show.S02/S02E03.mkv']).indices.size).toBe(0)
  expect(pick(['Dune.1984/Dune.mkv'], movie).indices.size).toBe(0)
  expect(pick(['Dune.2021.mkv', 'Dune.1984/Subs/en.srt'], movie).indices).toEqual(new Set([8]))
})

it('does not guess a movie or a season when the request is incomplete', () => {
  expect(pick(['Dune.mkv'], { ...movie, kind: 'unknown' }).reason).toBe('missing')
  expect(pick(pack, { ...episode, season: 0, episode: 0 }).reason).toBe('missing')
  expect(pick(['S02E03.mkv'], { ...episode, title: '', aliases: [] }).reason).toBe('missing')
})

it('respects the release year when the movie filename has no year', () => {
  const files = ['Dune.mkv', 'Dune.en.srt'].map((path, index) => ({ path, index, isVideo: !index }))
  expect(pickChatFiles(files, movie, 'Dune.1984.1080p').reason).toBe('missing')
})

it('rejects an earlier series and its subtitles without rejecting later seasons', () => {
  const paths = ['The.Office.2005.S02E03.mkv', 'The.Office.2001.S02E03.pt.srt', 'The.Office.2005.S02E03.pt.srt']
  const office = { ...episode, title: 'The Office', aliases: [], year: 2005 }
  expect(pick(paths, office).indices).toEqual(new Set([8, 10]))
  expect(pick(['The.Office.2001.S02E03.mkv'], office).indices.size).toBe(0)
  expect(pick(['Severance.2025.S02E03.mkv']).indices).toEqual(new Set([8]))
})

it('does not lose a candidate or subtitles ending in an audio codec', () => {
  const paths = ['Severance.S02E03.DTS.mkv', 'Severance.S02E03.DTS.srt']
  expect(pick(paths).indices).toEqual(new Set([8, 9]))
  expect(pick([...paths, 'Severance.S02E03.mkv']).reason).toBe('ambiguous')
  expect(pick(['Dune.2021.AAC.mkv'], movie).indices).toEqual(new Set([8]))
})

it('does not assign a bare subtitle when two series share its episode number', () => {
  const paths = ['Severance.S02E03.mkv', 'Other.S02E03.mkv', 'Subs/S02E03.srt', 'Subs/Ruptura.S02E03.srt']
  expect(pick(paths).indices).toEqual(new Set([8, 11]))
})

it('uses the specific season inside a multiple-season folder', () => {
  const root = 'Severance.S01-S02/'
  expect(pick([root + 'Season 2/S02E03.mkv', root + 'Subs/S02E03.srt']).indices).toEqual(new Set([8, 9]))
  expect(pick([root + 'Season 1/S02E03.mkv']).indices.size).toBe(0)
})

it('does not confuse a later remake with the chosen first season', () => {
  const uk = { ...episode, title: 'The Office', aliases: [], year: 2001, season: 1 }
  expect(pick(['The.Office.2005.S01E03.mkv'], uk).reason).toBe('missing')
  expect(pick(['The.Office.S01E03.mkv', 'The.Office.2005.S01E03.srt'], uk).indices).toEqual(new Set([8]))
})

it('requires a title on a bare video competing with a different series', () => {
  expect(pick(['S02E03.mkv', 'Other.S02E03.mkv']).reason).toBe('ambiguous')
})

it('uses the same implicit first season as the chat query', () => {
  const implicit = { ...episode, season: 0 }
  expect(pick(['S02E03.mkv'], implicit).reason).toBe('missing')
  expect(pick(['S02E03.mkv', 'S01E03.mkv', 'Subs/S01E03.pt.srt'], implicit).indices).toEqual(new Set([9, 10]))
})

it('uses the release to distinguish series years even on files with the same title', () => {
  const office = { ...episode, title: 'The Office', aliases: [], season: 1, year: 2001 }
  const release = 'The.Office.2005.S01'
  const files = ['The.Office.S01E03.mkv', 'The.Office.2001.S01E03.srt', 'The.Office.2005.S01E03.srt']
    .map((path, index) => ({ index, path, isVideo: index === 0 }))
  expect(pickChatFiles(files, office, release).reason).toBe('missing')
  expect(pickChatFiles(files, { ...office, year: 0 }, release).indices).toEqual(new Set([0, 2]))
})

it('does not ignore extra markers just because a different marker is in the title', () => {
  const show = { ...episode, title: 'Trailer Park Boys', aliases: [], season: 1 }
  const stem = 'Trailer.Park.Boys.S01E03'
  expect(pick([stem + '.Sample.mkv'], show).reason).toBe('missing')
  expect(pick([stem + '.mkv', stem + '.Sample.mkv', stem + '.Trailer.srt'], show).indices).toEqual(new Set([8]))
})

it('marks nothing when the chat itself doubts that the result is the requested title', () => {
  const found = pick(['The.Office.US.2005.S02E03.mkv'], { ...episode, title: 'The Office', aliases: [], year: 2001, doubtful: true })
  expect(found).toEqual({ indices: new Set(), reason: 'doubtful' })
})

it('leaves an E00 special or recap out of a season request', () => {
  expect(pick(['Severance.S02E00.Recap.mkv', 'Severance.S02E01.mkv'], { ...episode, episode: 0 }).indices).toEqual(new Set([9]))
})

// Names seen in real torrents.
it.each([
  ['a pack with a range of years', 'Future Man', 'Future Man S01-S03 (2017-2020) 720p', ['Season 1/Future Man S01E01 720p.mp4', 'Season 1/Future Man S01E02 720p.mp4'], 0],
  ['the same pack when the premiere is known', 'Future Man', 'Future Man S01-S03 (2017-2020) 720p', ['Season 1/Future Man S01E01 720p.mp4', 'Season 1/Future Man S01E02 720p.mp4'], 2017],
  ['single episodes in the folder of a pair', 'Harry Potter e a Pedra Filosofal', 'Harry.Potter.e.a.Pedra.Filosofal.S01E01-02.1080p', ['Harry.Potter.e.a.Pedra.Filosofal.S01E01.1080p.mkv', 'Harry.Potter.e.a.Pedra.Filosofal.S01E02.1080p.mkv'], 0],
])('marks the episode in %s', (_, title, release, names, year) => {
  const files = names.map((name, index) => ({ index, path: `${release}/${name}`, isVideo: true }))
  const found = pickChatFiles(files, { kind: 'tv', title, aliases: [], year, season: 1, episode: 1 }, release)
  expect([...found.indices]).toEqual([0])
})

it.each([
  ['a folder of a longer, different title', 'The Office', 'The Office US S01', 'The.Office.S01E01.mkv', 0],
  ['a range of years that starts after the premiere', 'The Office', 'The Office S01-S09 (2005-2013)', 'The.Office.S01E01.mkv', 2001],
  ['a folder of another episode', 'Show', 'Show.S01E02-03', 'Show.S01E01.mkv', 0],
])('marks nothing in %s', (_, title, release, name, year) => {
  const files = [{ index: 0, path: `${release}/${name}`, isVideo: true }]
  expect(pickChatFiles(files, { kind: 'tv', title, aliases: [], year, season: 1, episode: 1 }, release).indices.size).toBe(0)
})

it.each([
  ['Severance - S02E04 - 5.1 WEB-DL 1080p.mkv', 5], ['Severance.2x04-5.1.WEB-DL.mkv', 5],
  ['Severance - S02E09 - 10 bits WEB-DL.mkv', 10], ['Severance - S02E01 - 2 Audios.mkv', 2],
  ['Severance.2x09-10-bit.WEB-DL.mkv', 10], ['Severance.2x09-10bit.mkv', 10], ['Severance.2x01-2 Áudios.WEB-DL.mkv', 2],
  ['Severance-2x04-5.1AAC-WEB-DL-1080p.mkv', 5], ['Severance-2x04-5.1DD.mkv', 5], ['Severance-2x01-2-Áudios-WEB-DL.mkv', 2],
])('does not read %s as the next episode', (name, wanted) => {
  expect(pick([name], { ...episode, episode: wanted }).indices.size).toBe(0)
})

it('does not read the season before an ordinal episode as another episode', () => {
  expect(pick(['Ruptura S02/Ruptura Temporada 2 - 03º Episódio.mkv'], { ...episode, episode: 2 }).indices.size).toBe(0)
  expect(pick(['Ruptura S02/Ruptura Temporada 2 - 03º Episódio.mkv']).indices).toEqual(new Set([8]))
})

it('keeps a double subtitle away from a single episode', () => {
  expect(pick(['Severance.2x03.mkv', 'Subs/Severance.2x03-04.1080p.pt.srt']).indices).toEqual(new Set([8]))
})

it('does not read a number in the episode name as a second episode', () => {
  expect(pick(['Severance.S02E03 - 24 Hours.mkv', 'Subs/S02E03.srt']).indices).toEqual(new Set([8, 9]))
})

it('marks the episode inside a folder with the short name of the show', () => {
  const title = 'Harry Potter and the Philosophers Stone'
  const files = [1, 2].map(n => ({ index: n, path: `Harry Potter S01 2160p/Harry.Potter.and.the.Philosophers.Stone.S01E0${n}.mkv`, isVideo: true }))
  const found = pickChatFiles(files, { kind: 'tv', title, aliases: [], year: 0, season: 1, episode: 1 }, `${title} S01 2160p`)
  expect([...found.indices]).toEqual([1])
})
