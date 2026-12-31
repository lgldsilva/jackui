import { createHash } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import type { AudioFlags, SearchResult } from '../api/client'
import type { ChatRankCandidate, RankIntent, RankVerdict } from './chatRank'
import { RANK_SECTION_LIMIT, rankSearchResults, resultIdentity, sameTitle } from './chatRank'

type Release = {
  readonly id?: string
  readonly name: string
  readonly verdict: RankVerdict
  readonly hash?: boolean
  readonly tracker?: string
  readonly link?: string
  readonly seeds?: number
  readonly size?: number
  readonly cached?: boolean
  readonly source?: string
  readonly categoryId?: number
  readonly category?: string
  readonly mediaKind?: SearchResult['mediaKind']
  readonly audio?: Partial<AudioFlags>
}

type Ask = {
  readonly about: string
  readonly intent: Partial<RankIntent>
  readonly candidates?: readonly ChatRankCandidate[]
  readonly releases: readonly Release[]
  readonly first: string
}

const hashOf = (id: string) => createHash('sha1').update(id).digest('hex')
const GB = 1_000_000_000

function toResult(rel: Release): SearchResult {
  const id = rel.id ?? rel.name
  const hashed = rel.hash !== false
  const resolution = /(?:2160|1080|720)p/i.exec(rel.name)?.[0]
  const dual = /DUAL/i.test(rel.name)
  return {
    title: rel.name,
    tracker: rel.tracker ?? 'Pub',
    categoryId: rel.categoryId ?? 2000,
    category: rel.category ?? 'Movies',
    size: rel.size ?? 2 * GB,
    seeders: rel.seeds ?? 10,
    leechers: 1,
    age: '1d',
    magnetUri: hashed ? `magnet:?xt=urn:btih:${hashOf(id)}` : '',
    link: rel.link ?? (hashed ? '' : `https://priv/${id}`),
    infoHash: hashed ? hashOf(id) : '',
    publishDate: '2026-01-01',
    cached: rel.cached,
    mediaKind: rel.mediaKind,
    quality: { resolution, source: rel.source },
    audioFlags: {
      dual, dub: !dual && /DUB(?:LADO)?\b/i.test(rel.name), ptbr: false, multi: false, legendado: false, latino: false,
      ...rel.audio,
    },
  }
}

const identityOf = (ref: string) => (ref.includes('|') ? ref : hashOf(ref))
// By hash; a hash-less release (private tracker, link only) by the name, size, tracker and link it keeps.
const identityOfRelease = (rel: Release) => (rel.hash === false ? resultIdentity(toResult(rel)) : hashOf(rel.id ?? rel.name))

const ASKS: readonly Ask[] = [
  {
    about: 'Duna 2021',
    intent: { title: 'Duna', aliases: ['Dune'], year: 2021, kind: 'movie' },
    releases: [
      { name: 'Dune.2021.1080p.BluRay.x264', verdict: 'serve', seeds: 25, size: 2.2 * GB },
      { name: 'Dune.2021.2160p.UHD.BluRay', verdict: 'serve', seeds: 40, size: 7.5 * GB },
      { name: 'Dune.1984.1080p.BluRay', verdict: 'other' },
      { name: 'Dune.Part.Two.2024.1080p.WEB-DL', verdict: 'other' },
      { name: 'Dune.2021.1080p.CAM.XviD', verdict: 'serve', seeds: 100, source: 'CAM', size: 1.4 * GB },
      { name: 'Dune.2021.1080p.DUAL.RU-EN', verdict: 'serve', seeds: 30, size: 4 * GB },
      { name: 'Dune.1080p.WEB-DL', verdict: 'uncertain', seeds: 60 },
    ],
    // 1080p before 2160p before the cinema copy; the yearless one is only uncertain.
    first: 'Dune.2021.1080p.BluRay.x264',
  },
  {
    about: 'Duna 2021 dublada',
    intent: { title: 'Duna', aliases: ['Dune'], year: 2021, kind: 'movie', audio: 'dubbed' },
    releases: [
      { name: 'Dune.2021.1080p.BluRay.DUB', verdict: 'serve', seeds: 12 },
      { name: 'Dune.2021.1080p.WEB-DL.DUAL', verdict: 'uncertain', seeds: 90 },
      { name: 'Dune.2021.2160p.DUBLADO', verdict: 'serve', seeds: 50, size: 8 * GB },
      { name: 'Dune.2021.1080p.WEB-DL', verdict: 'serve', seeds: 80 },
    ],
    // DUAL RU-EN exists: dual is not dubbed.
    first: 'Dune.2021.1080p.BluRay.DUB',
  },
  {
    about: 'The Office 2005',
    intent: { title: 'The Office', aliases: [], year: 2005, kind: 'tv' },
    releases: [
      { name: 'The.Office.US.S01E01.1080p.BluRay.x264', verdict: 'serve', seeds: 15 },
      { name: 'The.Office.US.2005.S01E01.1080p', verdict: 'serve', seeds: 25 },
      { name: 'The.Office.2001.S01E01.1080p.WEB-DL', verdict: 'other' },
      { name: 'The.Office.UK.2001.S01E01.1080p', verdict: 'other' },
    ],
    // A year before the premiere is another series.
    first: 'The.Office.US.2005.S01E01.1080p',
  },
  {
    about: 'The Office 2001',
    intent: { title: 'The Office', aliases: [], year: 2001, kind: 'tv' },
    releases: [
      { name: 'The.Office.2001.S01E01.1080p.WEB-DL', verdict: 'serve', seeds: 8 },
      { name: 'The.Office.UK.2001.S01E01.1080p', verdict: 'serve', seeds: 22 },
      { name: 'The.Office.US.2005.S01E01.1080p', verdict: 'serve' },
      { name: 'The.Office.US.S01E01.1080p.BluRay.x264', verdict: 'serve' },
    ],
    // Without a catalog the 2005 one cannot be refused, only ordered below.
    first: 'The.Office.UK.2001.S01E01.1080p',
  },
  {
    about: 'Ruptura S02E03',
    intent: { title: 'Ruptura', aliases: ['Severance'], year: 2022, kind: 'tv', season: 2, episode: 3 },
    releases: [
      { name: 'Ruptura.S02E03.2025.1080p.WEB-DL.DUAL', verdict: 'serve', seeds: 38, size: 1.5 * GB },
      { name: 'Severance.S02E03.1080p.WEB.H264-NOSHOW', verdict: 'serve', seeds: 19, size: 1.4 * GB },
      { name: 'Severance Temporada 2 Episódio 03 [1080p]', verdict: 'serve', seeds: 5 },
      { name: 'Severance.S02E03E04.1080p', verdict: 'serve', seeds: 10 },
      { name: 'Severance.S02E05.1080p', verdict: 'other' },
      { name: 'Severance.S01E03.1080p', verdict: 'other' },
      { name: 'Severance.-.05.[1080p]', verdict: 'other' },
      { name: 'Severance.S02.1080p.WEB-DL', verdict: 'uncertain', seeds: 70 },
      { name: 'Severance.1080p.WEB-DL', verdict: 'uncertain', seeds: 60 },
      { name: 'Severance.-.03.[1080p]', verdict: 'uncertain', seeds: 50 },
    ],
    // 2025 is the season's year; the 20+ seed band wins over 5-19 at equal resolution.
    first: 'Ruptura.S02E03.2025.1080p.WEB-DL.DUAL',
  },
  {
    about: 'Ruptura S02 (temporada)',
    intent: { title: 'Ruptura', aliases: ['Severance'], year: 2022, kind: 'tv', season: 2 },
    releases: [
      { name: 'Severance.S02.COMPLETE.1080p.WEB-DL', verdict: 'serve', seeds: 30, size: 6 * GB },
      { name: 'Severance.S02.1080p.WEB-DL', verdict: 'serve', seeds: 12, size: 6 * GB },
      { name: 'Severance.S02.2160p.WEB-DL', verdict: 'serve', seeds: 40, size: 14 * GB },
      { name: 'Severance.S01-S02.1080p.WEB-DL', verdict: 'uncertain', seeds: 80 },
      { name: 'Severance.1080p.WEB-DL', verdict: 'uncertain', seeds: 70 },
      { name: 'Severance.S02E03.1080p.WEB.H264-NOSHOW', verdict: 'other', seeds: 90 },
      { name: 'Severance.S01.COMPLETE.1080p', verdict: 'other' },
    ],
    first: 'Severance.S02.COMPLETE.1080p.WEB-DL',
  },
  {
    about: 'só Severance',
    intent: { title: 'Severance', aliases: [], kind: 'tv' },
    releases: [
      { name: 'Severance.S02E03.1080p', verdict: 'serve', seeds: 20 },
      { name: 'Severance.S01.1080p', verdict: 'serve', seeds: 12 },
      { name: 'Severance.S01-S02.1080p', verdict: 'serve', seeds: 10 },
      { name: 'Severance.S02E03.1080p.CAM', verdict: 'serve', seeds: 200, source: 'CAM' },
      { name: 'Breaking.Bad.S01E01.1080p', verdict: 'other', seeds: 300 },
    ],
    // Only the series was asked: anything of it serves.
    first: 'Severance.S02E03.1080p',
  },
  {
    about: 'Friends 1994 S02E03',
    intent: { title: 'Friends', aliases: [], year: 1994, kind: 'tv', season: 2, episode: 3 },
    releases: [
      { name: 'Friends.1994.S02E03.1080p.BluRay', verdict: 'serve', seeds: 33 },
      { name: 'Friends (1994) - S02E03 - 5.1 Dublado.mkv', verdict: 'serve', seeds: 20, size: 3 * GB },
      { name: 'Friends (1994) - 2ª Temporada - Episódio 03.mkv', verdict: 'serve', seeds: 9 },
      { name: 'Friends.1994.S02E03-E04.1080p', verdict: 'serve', seeds: 4 },
      { name: 'Friends.1994.S02.1080p.BluRay', verdict: 'uncertain', seeds: 100 },
      { name: 'Friends.Temporada.2.Completa.1080p', verdict: 'uncertain', seeds: 90 },
      { name: 'Friends.S01-S10.Complete.1080p.BluRay', verdict: 'uncertain', seeds: 80 },
      { name: 'Friends (1994) - 2ª Temporada - 03.mkv', verdict: 'uncertain', seeds: 70 },
      { name: 'Friends.1994.S02E04.mkv', verdict: 'other' },
      { name: 'Friends.1994.S03E03.mkv', verdict: 'other' },
      { name: 'Friends.S05E03.1080p', verdict: 'other' },
    ],
    first: 'Friends.1994.S02E03.1080p.BluRay',
  },
  {
    about: 'Friends 1994 S02 (temporada)',
    intent: { title: 'Friends', aliases: [], year: 1994, kind: 'tv', season: 2 },
    releases: [
      { name: 'Friends.Temporada.2.Completa.1080p', verdict: 'serve', seeds: 44, size: 5 * GB },
      { name: 'Friends.1994.S02.1080p.BluRay', verdict: 'serve', seeds: 21, size: 6 * GB },
      { name: 'Friends 2ª Temporada Completa 1080p', verdict: 'serve', seeds: 20, size: 7 * GB },
      { name: 'Friends.S01-S10.Complete.1080p.BluRay', verdict: 'uncertain', seeds: 100 },
      { name: 'Friends.1994.1080p.BluRay', verdict: 'uncertain', seeds: 90 },
      { name: 'Friends (1994) - Temporadas 1 e 3.mkv', verdict: 'other' },
      { name: 'Friends.S02E03.1080p', verdict: 'other', seeds: 80 },
      { name: 'Friends.1994.S05.1080p', verdict: 'other' },
    ],
    first: 'Friends.Temporada.2.Completa.1080p',
  },
  {
    about: 'Chernobyl 2019 S01E03',
    intent: { title: 'Chernobyl', aliases: [], year: 2019, kind: 'tv', season: 1, episode: 3 },
    releases: [
      { name: 'Chernobyl.S01E03.1080p.WEB-DL', verdict: 'serve', seeds: 120 },
      { name: 'Chernobyl.S01E02-E04.1080p', verdict: 'serve', seeds: 30, size: 6 * GB },
      { name: 'Chernobyl.S01E03.720p.WEB-DL', verdict: 'serve', seeds: 200 },
      { name: 'Chernobyl.S01.1080p.WEB-DL', verdict: 'uncertain', seeds: 150 },
      { name: 'Chernobyl.2019.1080p.WEB-DL', verdict: 'uncertain', seeds: 140 },
      { name: 'Chernobyl.S01E01.mkv', verdict: 'other' },
      { name: 'Chernobyl.S05E03.mkv', verdict: 'other' },
    ],
    first: 'Chernobyl.S01E03.1080p.WEB-DL',
  },
  {
    about: '1917 2019 (dois trackers, mesmo hash)',
    intent: { title: '1917', aliases: [], year: 2019, kind: 'movie' },
    releases: [
      { name: '1917.2019.1080p.WEB-DL', id: '1917-1080', verdict: 'serve', tracker: 'TPB', seeds: 3, size: 4 * GB },
      { name: '1917 2019 1080p WEB-DL', id: '1917-1080', verdict: 'serve', tracker: 'RARBG', seeds: 45, size: 4 * GB },
      { name: '1917.2019.2160p.UHD.BluRay', verdict: 'serve', seeds: 60, size: 12 * GB },
      { name: '1917.1080p.WEB-DL', verdict: 'uncertain', seeds: 70 },
      { name: 'Skyfall.2012.1080p', verdict: 'other' },
    ],
    // One entry per infoHash, carrying the best seeds of its live rows.
    first: '1917-1080',
  },
  {
    about: 'Blade Runner 2049 2017',
    intent: { title: 'Blade Runner 2049', aliases: [], year: 2017, kind: 'movie' },
    releases: [
      { name: 'Blade.Runner.2049.2017.1080p', verdict: 'serve' },
      { name: 'Blade.Runner.2049.1080p', verdict: 'uncertain' },
      { name: 'Blade.Runner.1982.1080p', verdict: 'other' },
      { name: 'Blade.Runner.Black.Lotus.2021.S01E01.1080p', verdict: 'other' },
    ],
    // 2049 is part of the title, not a year.
    first: 'Blade.Runner.2049.2017.1080p',
  },
  {
    about: 'Blade Runner sem ano',
    intent: { title: 'Blade Runner', aliases: [], kind: 'movie' },
    releases: [
      { name: 'Blade.Runner.1982.1080p.BluRay', verdict: 'serve', seeds: 19 },
      { name: 'Blade.Runner.1982.1080p.WEB-DL', id: 'br1982', tracker: 'RARBG', verdict: 'serve', seeds: 20, size: 2 * GB + 5 },
      { name: 'Blade.Runner.The.Final.Cut.1982.1080p', verdict: 'uncertain' },
      { name: 'Blade.Runner.2049.1080p', verdict: 'uncertain' },
      { name: 'Blade.Runner.2049.2017.1080p', verdict: 'uncertain' },
    ],
    first: 'br1982',
  },
  {
    about: 'La Casa de Papel S03',
    intent: { title: 'La Casa de Papel', aliases: ['Money Heist'], year: 2017, kind: 'tv', season: 3 },
    releases: [
      { name: 'La.Casa.de.Papel.S03.1080p.WEB-DL', id: 'lcdp-s03', verdict: 'serve', tracker: 'TPB', seeds: 17 },
      { name: 'La Casa de Papel S03 1080p WEB-DL', id: 'lcdp-s03', verdict: 'serve', tracker: 'HDB', seeds: 0, cached: true },
      { name: 'Money.Heist.S03.1080p.NF.WEB-DL', verdict: 'serve', seeds: 4 },
      { name: 'Money.Heist.S03.720p.WEB-DL', verdict: 'serve', seeds: 0 },
      { name: 'La.Casa.de.Papel.S03.1080p', id: 'lcdp-s03-only-history', tracker: 'Old', hash: false, link: 'https://old/1', verdict: 'serve', seeds: 500, cached: true },
      { name: 'Money.Heist.S03E05.1080p', verdict: 'other' },
      { name: 'La.Casa.de.Papel.S02.1080p', verdict: 'other' },
      { name: 'La.Casa.de.Papel.S04-S05.1080p', verdict: 'other' },
      { name: 'La.Casa.de.Papel.1080p.WEB-DL', verdict: 'uncertain', seeds: 60 },
    ],
    // History rows are "seen before": their seeds never count as available.
    first: 'lcdp-s03',
  },
  {
    about: 'Arcane S02E01 em 2160p',
    intent: { title: 'Arcane', aliases: [], kind: 'tv', season: 2, episode: 1, resolution: '2160p' },
    releases: [
      { name: 'Arcane.S02E01.2160p.NF.WEB-DL', verdict: 'serve', seeds: 6, size: 5 * GB },
      { name: 'Arcane.S02E01.1080p.NF.WEB-DL', verdict: 'serve', seeds: 400 },
      { name: 'Arcane.S01.1080p.NF.WEB-DL', verdict: 'other', seeds: 500 },
      { name: 'Arcane.S02.2160p.NF.WEB-DL', verdict: 'uncertain', seeds: 300 },
    ],
    // The asked resolution comes before seeds.
    first: 'Arcane.S02E01.2160p.NF.WEB-DL',
  },
  {
    about: 'The Bear S02E05 dublado',
    intent: { title: 'The Bear', aliases: [], kind: 'tv', season: 2, episode: 5, audio: 'dubbed' },
    releases: [
      { name: 'The.Bear.S02E05.1080p.WEB-DL.DUB', verdict: 'serve', seeds: 7 },
      { name: 'The.Bear.S02E05.1080p.WEB-DL', verdict: 'serve', seeds: 90 },
      { name: 'The.Bear.S02E05.1080p.WEB-DL.DUAL', verdict: 'uncertain', seeds: 80 },
      { name: 'The.Bear.S02.1080p.WEB-DL.DUB', verdict: 'uncertain', seeds: 70 },
      { name: 'The.Bear.S01E05.1080p.WEB-DL', verdict: 'other', seeds: 60 },
    ],
    first: 'The.Bear.S02E05.1080p.WEB-DL.DUB',
  },
  {
    about: 'Rocky IV 1985',
    intent: { title: 'Rocky IV', aliases: [], year: 1985, kind: 'movie' },
    releases: [
      { name: 'Rocky.IV.1985.1080p.BluRay', verdict: 'serve', seeds: 26 },
      { name: 'Rocky.IV.1985.1080p.BluRay.DUB', verdict: 'serve', seeds: 26, size: 2.1 * GB },
      { name: 'Rocky.IV.1985.720p.BluRay', verdict: 'serve', seeds: 27 },
      { name: 'Rocky.IV.1080p', verdict: 'uncertain', seeds: 50 },
      { name: 'Rocky.III.1982.1080p.BluRay', verdict: 'other' },
      { name: 'Rocky.1976.1080p.BluRay', verdict: 'other' },
    ],
    first: 'Rocky.IV.1985.1080p.BluRay',
  },
  {
    about: 'Avatar 2009',
    intent: { title: 'Avatar', aliases: [], year: 2009, kind: 'movie' },
    releases: [
      { name: 'Avatar.2009.1080p.BluRay', verdict: 'serve', seeds: 20 },
      { name: 'Avatar.2009.2160p.REMUX', verdict: 'serve', seeds: 40, size: 20 * GB },
      { name: 'Avatar.2009.1080p.WEB-DL', id: 'avatar-history', tracker: 'Old', hash: false, link: 'https://old/2', verdict: 'serve', seeds: 900, cached: true },
      { name: 'Avatar.The.Way.of.Water.2022.2160p', verdict: 'other', seeds: 800 },
      { name: 'Avatar.The.Last.Airbender.2010.1080p', verdict: 'other' },
    ],
    first: 'Avatar.2009.1080p.BluRay',
  },
  {
    about: 'Shōgun 2024 S01E04',
    intent: { title: 'Shōgun', aliases: ['Shogun'], year: 2024, kind: 'tv', season: 1, episode: 4 },
    releases: [
      { name: 'Shogun.2024.S01E04.1080p.WEB-DL', id: 'shogun-e04', verdict: 'serve', tracker: 'TPB', seeds: 14 },
      { name: 'Shōgun.2024.S01E04.1080p.WEB-DL', id: 'shogun-e04', verdict: 'serve', tracker: 'HDB', seeds: 11 },
      { name: 'Shogun.S01E04.1080p.WEB-DL', verdict: 'serve', seeds: 4 },
      { name: 'Shogun.2024.S01.1080p.WEB-DL', verdict: 'uncertain', seeds: 100 },
      { name: 'Shogun.2024.S01E03.1080p.WEB-DL', verdict: 'other' },
      { name: 'Shogun.1980.S01E04.1080p', verdict: 'other' },
    ],
    first: 'shogun-e04',
  },
  {
    about: 'Oppenheimer 2023 (tracker privado sem hash)',
    intent: { title: 'Oppenheimer', aliases: [], year: 2023, kind: 'movie' },
    releases: [
      { name: 'Oppenheimer.2023.1080p.WEB-DL', id: 'opp-pub', verdict: 'serve', seeds: 100 },
      { name: 'Oppenheimer.2023.1080p.WEB-DL', id: 'opp-a1', hash: false, tracker: 'PrivA', link: 'https://priv/a/1', verdict: 'serve', seeds: 5, size: 1 * GB },
      { name: 'Oppenheimer.2023.1080p.WEB-DL', id: 'opp-b1', hash: false, tracker: 'PrivB', link: 'https://priv/b/1', verdict: 'serve', seeds: 5, size: 1 * GB },
      { name: 'Oppenheimer.2023.1080p.WEB-DL', id: 'opp-a2', hash: false, tracker: 'PrivA', link: 'https://priv/a/2', verdict: 'serve', seeds: 5, size: 1.5 * GB },
      { name: 'Oppenheimer.2023.2160p.WEB-DL', id: 'opp-a3', hash: false, tracker: 'PrivA', link: 'https://priv/a/3', verdict: 'serve', seeds: 5, size: 1 * GB },
    ],
    // Without a hash the tie-break is name, size, tracker and link.
    first: 'opp-pub',
  },
]

const INTENT: RankIntent = {
  title: '', aliases: [], year: 0, kind: 'unknown', season: 0, episode: 0, resolution: '', audio: '',
}

function run(ask: Ask, shuffle?: (list: SearchResult[]) => SearchResult[], limit?: number) {
  const results = ask.releases.map(toResult)
  return rankSearchResults(shuffle ? shuffle(results) : results, { ...INTENT, ...ask.intent }, ask.candidates ?? [], limit)
}

function sectionsOf(out: ReturnType<typeof rankSearchResults>): Record<string, RankVerdict> {
  const section: Record<string, RankVerdict> = {}
  for (const verdict of ['serve', 'uncertain', 'other'] as const) {
    for (const item of out[verdict]) section[resultIdentity(item)] = verdict
  }
  return section
}

describe('the table: real release names against 20 requests', () => {
  it.each(ASKS.map((ask, i) => [ask.about, i] as const))('%s', (_about, i) => {
    const ask = ASKS[i]
    const out = run(ask)
    const sections = sectionsOf(out)
    expect(ask.releases.length).toBeGreaterThan(0)
    for (const rel of ask.releases) {
      expect(sections[identityOfRelease(rel)], rel.name).toBe(rel.verdict)
    }
    const first = out.serve[0] ?? out.uncertain[0] ?? out.other[0]
    expect(resultIdentity(first)).toBe(identityOf(ask.first))
  })

  it('has at least 60 release names over exactly 20 requests', () => {
    const names = new Set(ASKS.flatMap(ask => ask.releases.map(r => r.name)))
    expect(ASKS).toHaveLength(20)
    expect(names.size).toBeGreaterThanOrEqual(60)
  })

  it('takes the first place from the hash-less tracker and link when there is no hash', () => {
    const out = run(ASKS[19])
    expect(out.serve.slice(1).map(r => `${r.tracker}|${r.link}`)).toEqual([
      'PrivA|https://priv/a/1', 'PrivB|https://priv/b/1', 'PrivA|https://priv/a/2', 'PrivA|https://priv/a/3',
    ])
  })
})

describe('properties', () => {
  const seeded = (seed: number) => () => {
    seed = (seed * 1664525 + 1013904223) >>> 0
    return seed / 2 ** 32
  }
  const shuffled = (seed: number) => (list: SearchResult[]) => {
    const rand = seeded(seed)
    return list.map(v => ({ v, k: rand() })).sort((a, b) => a.k - b.k).map(({ v }) => v)
  }

  it.each(ASKS.map((ask, i) => [ask.about, i] as const))('input order does not change the result: %s', (_about, i) => {
    const ask = ASKS[i]
    const base = run(ask)
    const shape = (out: ReturnType<typeof rankSearchResults>) => (['serve', 'uncertain', 'other'] as const)
      .map(v => [out.total[v], out[v].map(r => [resultIdentity(r), r.title, r.seeders, r.rank] as const)])
    for (let seed = 1; seed <= 6; seed++) expect(shape(run(ask, shuffled(seed)))).toEqual(shape(base))
  })

  it('puts every entry in the section of its verdict', () => {
    for (const ask of ASKS) {
      const out = run(ask)
      expect(out.serve.every(r => r.rank.verdict === 'serve')).toBe(true)
      expect(out.uncertain.every(r => r.rank.verdict === 'uncertain' && r.rank.reason)).toBe(true)
      expect(out.other.every(r => r.rank.verdict === 'other' && r.rank.reason)).toBe(true)
    }
  })

  it('counts every entry, shown or not, and limits each section only after ordering', () => {
    for (const ask of ASKS) {
      const results = ask.releases.map(toResult)
      const groups = new Set(results.map(r => r.infoHash || `${r.tracker}|${r.link}`))
      const out = run(ask, undefined, 2)
      const { total } = out
      expect(total.serve + total.uncertain + total.other).toBe(groups.size)
      for (const v of ['serve', 'uncertain', 'other'] as const) {
        expect(out[v]).toHaveLength(Math.min(2, total[v]))
      }
      const full = run(ask)
      for (const v of ['serve', 'uncertain', 'other'] as const) {
        expect(full[v].slice(0, 2).map(resultIdentity)).toEqual(out[v].map(resultIdentity))
        expect(full[v]).toHaveLength(Math.min(RANK_SECTION_LIMIT, total[v]))
      }
    }
  })

  it('keeps every criterion of the order in sequence', () => {
    const base: Release = { name: 'Dune.2021.1080p.BluRay', verdict: 'serve', seeds: 50, size: 2 * GB }
    const ask = (releases: readonly Release[]): string[] => run({ about: 'order', intent: { title: 'Duna', aliases: ['Dune'], year: 2021 }, releases, first: '' })
      .serve.map(resultIdentity)
    const pairs: ReadonlyArray<readonly [Release, Release]> = [
      // Not a cinema recording beats seeds.
      [base, { name: 'Dune.2021.1080p.BluRay', id: 'cam', verdict: 'serve', seeds: 500, source: 'TS', size: 1 * GB }],
      // Current seeds beat resolution (720p with seeds beats 1080p without seeds).
      [
        { name: 'Dune.2021.720p.BluRay', id: '720-seeded', verdict: 'serve', seeds: 50, size: 2 * GB },
        { name: 'Dune.2021.1080p.BluRay', id: '1080-dead', verdict: 'serve', seeds: 0, size: 1 * GB },
      ],
      // Resolution beats the seed band.
      [base, { name: 'Dune.2021.2160p.BluRay', verdict: 'serve', seeds: 900, size: 1 * GB }],
      // The seed band beats size.
      [base, { name: 'Dune.2021.1080p.BluRay', id: 'few', verdict: 'serve', seeds: 19, size: 1 * GB }],
      // Smaller size wins ties.
      [base, { name: 'Dune.2021.1080p.BluRay', id: 'big', verdict: 'serve', seeds: 50, size: 3 * GB }],
    ]
    for (const [first, second] of pairs) {
      const want = [identityOfRelease(first), identityOfRelease(second)]
      expect(ask([first, second])).toEqual(want)
      expect(ask([second, first])).toEqual(want)
    }
  })
})

describe('a group by infoHash', () => {
  it('merges the trackers, keeps the best seeds and the name that fits', () => {
    const [item] = run(ASKS[10]).serve
    expect(item.alsoIn).toEqual(['TPB'])
    expect(item.tracker).toBe('RARBG')
    expect(item.seeders).toBe(45)
    expect(item.rank).toEqual({ verdict: 'serve', seeds: 45, seenBefore: false, complete: false })
    expect(item.magnetUri).toContain('xt=urn:btih:')
    expect(resultIdentity(item)).toBe(hashOf('1917-1080'))
  })

  it('demotes to uncertain when the members contradict each other', () => {
    const out = rankSearchResults([
      { ...toResult({ name: 'Dune.2021.1080p', verdict: 'serve' }), tracker: 'A' },
      { ...toResult({ name: 'Dune.2021.1080p', verdict: 'serve' }), tracker: 'B', title: 'Dune.1984.1080p' },
    ], { ...INTENT, title: 'Dune', year: 2021 })
    expect(out.total).toEqual({ serve: 0, uncertain: 1, other: 0 })
    expect(out.uncertain[0].rank).toMatchObject({ verdict: 'uncertain', reason: 'conflict', seeds: 10 })
  })

  it('keeps the best compatible evidence when a member states less', () => {
    const base = toResult({ name: 'Severance.S02E03.1080p', verdict: 'serve' })
    const out = rankSearchResults([base, { ...base, tracker: 'B', title: 'Severance.1080p', seeders: 99 }], { ...INTENT, title: 'Severance', season: 2, episode: 3 })
    expect(out.total.serve).toBe(1)
    expect(out.serve[0].title).toBe('Severance.S02E03.1080p')
    expect(out.serve[0].seeders).toBe(99)
    expect(out.serve[0].rank).toMatchObject({ verdict: 'serve', seeds: 99 })
  })

  it('folds a hash-less listing of the same tracker, name and size into the hashed one', () => {
    const hashed = { ...toResult({ name: 'Dune.2021.1080p', verdict: 'serve' }), tracker: 'Same', seeders: 5 }
    const linkOnly = { ...toResult({ name: 'Dune.2021.1080p', verdict: 'serve', hash: false }), tracker: 'Same', link: 'https://same/1', seeders: 7 }
    const out = rankSearchResults([linkOnly, hashed], { ...INTENT, title: 'Dune', year: 2021 })
    expect(out.total).toEqual({ serve: 1, uncertain: 0, other: 0 })
    expect(out.serve[0].seeders).toBe(7)
    expect(out.serve[0].rank.seeds).toBe(7)
    expect(out.serve[0].magnetUri).not.toBe('')
  })

  it('says "complete season" only when the name says so', () => {
    const out = run(ASKS[8])
    const complete = Object.fromEntries(out.serve.map(r => [r.title, r.rank.complete]))
    expect(complete).toEqual({
      'Friends.Temporada.2.Completa.1080p': true,
      'Friends 2ª Temporada Completa 1080p': true,
      'Friends.1994.S02.1080p.BluRay': false,
    })
  })
})

describe('the catalog tells same-title series apart', () => {
  const catalog: readonly ChatRankCandidate[] = [
    { title: 'The Office', year: 2005, kind: 'tv' },
    { title: 'The Office', year: 2001, kind: 'tv' },
    { title: 'The Office', year: 2015, kind: 'movie' },
  ]

  it('asks for the 2001 one and gets 2005: uncertain only with the catalog', () => {
    const ask = ASKS[3]
    const without = sectionsOf(run(ask))
    const withCatalog = run({ ...ask, candidates: catalog })
    expect(without[hashOf('The.Office.US.2005.S01E01.1080p')]).toBe('serve')
    expect(withCatalog.total).toEqual({ serve: 2, uncertain: 2, other: 0 })
    expect(withCatalog.uncertain.map(r => r.rank.reason)).toEqual(['otherSeries', 'otherSeries'])
    expect(withCatalog.uncertain.map(r => r.title).sort()).toEqual([
      'The.Office.US.2005.S01E01.1080p', 'The.Office.US.S01E01.1080p.BluRay.x264',
    ])
  })

  it('asks for the 2005 one and gets 2001: another year, with or without the catalog', () => {
    const ask = ASKS[2]
    expect(run(ask).total).toEqual({ serve: 2, uncertain: 0, other: 2 })
    const withCatalog = run({ ...ask, candidates: catalog })
    expect(withCatalog.total).toEqual({ serve: 1, uncertain: 1, other: 2 })
    expect(withCatalog.uncertain.map(r => [r.title, r.rank.reason])).toEqual([['The.Office.US.S01E01.1080p.BluRay.x264', 'otherSeries']])
    expect(withCatalog.other.map(r => r.rank.reason)).toEqual(['year', 'year'])
  })

  it('does not use the catalog for movies or without an asked year', () => {
    const results = [
      toResult({ name: 'The.Office.2005.S01E01.1080p', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'The.Office.1080p', verdict: 'serve', categoryId: 5000 }),
    ]
    expect(rankSearchResults(results, { ...INTENT, title: 'The Office', kind: 'tv' }, catalog).total).toEqual({ serve: 2, uncertain: 0, other: 0 })
    const movie = rankSearchResults(results, { ...INTENT, title: 'The Office', kind: 'movie', year: 2005 }, catalog)
    expect(movie.uncertain.map(r => r.rank.reason)).toEqual(['noYear'])
  })

  it('matches other same-title series by originalTitle when localized titles differ', () => {
    const localizedCatalog: readonly ChatRankCandidate[] = [
      { title: 'Escritorio Britanico', originalTitle: 'The Office', year: 2001, kind: 'tv' },
      { title: 'Escritorio Americano', originalTitle: 'The Office', year: 2005, kind: 'tv' },
    ]
    const results = [
      toResult({ name: 'The.Office.2001.S01E01.1080p', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'The.Office.2005.S01E01.1080p', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'The.Office.S01E01.1080p', verdict: 'serve', categoryId: 5000 }),
    ]
    const ranked = rankSearchResults(
      results,
      { ...INTENT, title: 'Escritorio Britanico', aliases: ['The Office'], year: 2001, kind: 'tv', season: 1, episode: 1 },
      localizedCatalog,
    )
    expect(ranked.serve.map(r => r.title)).toEqual(['The.Office.2001.S01E01.1080p'])
    expect(ranked.uncertain.map(r => [r.title, r.rank.reason]).sort()).toEqual([
      ['The.Office.2005.S01E01.1080p', 'otherSeries'],
      ['The.Office.S01E01.1080p', 'otherSeries'],
    ])
  })
})

describe('audio', () => {
  it('labels dual audio as not proving Portuguese only when dubbed was asked', () => {
    const results = [
      toResult({ name: 'Dune.2021.1080p.DUAL.RU-EN', verdict: 'serve' }),
      toResult({ name: 'Dune.2021.1080p.DUAL', verdict: 'serve' }),
      toResult({ name: 'Dune.2021.1080p.DUB', verdict: 'serve' }),
    ]
    const dual = rankSearchResults(results, { ...INTENT, title: 'Dune', year: 2021, audio: 'dual' })
    expect(dual.total).toEqual({ serve: 3, uncertain: 0, other: 0 })
    expect(dual.serve.map(r => r.audioFlags?.dual)).toEqual([true, true, false])
    const dubbed = rankSearchResults(results, { ...INTENT, title: 'Dune', year: 2021, audio: 'dubbed' })
    expect(dubbed.serve.map(r => r.title)).toEqual(['Dune.2021.1080p.DUB'])
    expect(dubbed.uncertain.map(r => r.rank.reason)).toEqual(['dualDub', 'dualDub'])
  })
})

describe('history rows', () => {
  it('marks a torrent that only history knows as seen before, without available seeds', () => {
    const [item] = run(ASKS[13]).serve
    expect(item.rank).toEqual({ verdict: 'serve', seeds: 17, seenBefore: false, complete: false })
    const seen = rankSearchResults([{ ...toResult({ name: 'Dune.2021.1080p', verdict: 'serve', seeds: 77 }), cached: true }], { ...INTENT, title: 'Dune', year: 2021 })
    expect(seen.serve[0].rank).toMatchObject({ seeds: 0, seenBefore: true })
    expect(seen.serve[0].seeders).toBe(77)
  })
})

// Names come from strangers' torrents: none may freeze the page.
describe('hostile names', () => {
  const units = [' ', '1 ', '1ª ', '1 , ', '1ª , ', '1 e ', 'e1 ', 'S01E01 ', 'E01 , ', 'e01  ', '[a] ', '[] - ', '(a)._-',
    'www.a.com ', 'Episódio 1 , ', 'Temporada 1 , ', 'Temporada 1 e ', 'S1-', '1 - ', '6 eps ', '1.0.', 'x'.repeat(300)]
  it.each(units)('answers quickly to many "%s"', (unit) => {
    const results = [['', '!'], ['Friends S01', 'x'], ['S01E01', ' Temporad'], ['Dune', '.2021']]
      .map(([head, tail], i) => ({ ...toResult({ name: head + unit.repeat(40) + tail, verdict: 'serve' }), tracker: `T${i}` }))
    const started = performance.now()
    rankSearchResults(results, { ...INTENT, title: 'Friends', aliases: ['Dune'], year: 1994, season: 1, episode: 1 }, [], 3)
    expect(performance.now() - started).toBeLessThan(500)
  })
})

describe('review regressions', () => {
  it('requires title numbers in the title part, not in audio/technical metadata', () => {
    const out = rankSearchResults([
      toResult({ name: 'Duna (2021) 1080p BluRay x264 [2 Áudios]', verdict: 'other', seeds: 61 }),
      toResult({ name: 'Duna.Parte.Dois.2024.1080p.BluRay', verdict: 'serve', seeds: 6 }),
      toResult({ name: 'Duna 2 Áudios', verdict: 'other' }),
      toResult({ name: 'Duna 2 CDs', verdict: 'other' }),
      toResult({ name: 'Duna 5.1', verdict: 'other' }),
      toResult({ name: 'Duna DDP2.0', verdict: 'other' }),
      toResult({ name: 'Duna x2', verdict: 'other' }),
      toResult({ name: 'Duna.II.2024.1080p', verdict: 'serve' }),
      toResult({ name: 'Duna.Parte.2.2024.1080p', verdict: 'serve' }),
    ], { ...INTENT, title: 'Duna 2', aliases: ['Dune Part Two'], kind: 'movie' })
    expect(out.serve.map(r => r.title).sort()).toEqual([
      'Duna.II.2024.1080p',
      'Duna.Parte.2.2024.1080p',
      'Duna.Parte.Dois.2024.1080p.BluRay',
    ])
    const reviewerPair = rankSearchResults([
      toResult({ name: 'Duna (2021) 1080p BluRay x264 [2 Áudios]', verdict: 'other', seeds: 61 }),
      toResult({ name: 'Duna.Parte.Dois.2024.1080p.BluRay', verdict: 'serve', seeds: 6 }),
    ], { ...INTENT, title: 'Duna 2', aliases: ['Dune Part Two'], kind: 'movie' })
    expect(reviewerPair.serve.map(r => r.title)).toEqual(['Duna.Parte.Dois.2024.1080p.BluRay'])
    expect(reviewerPair.other.map(r => r.title)).toEqual(['Duna (2021) 1080p BluRay x264 [2 Áudios]'])
    expect(out.other.map(r => r.title)).toEqual(expect.arrayContaining([
      'Duna (2021) 1080p BluRay x264 [2 Áudios]',
      'Duna 2 Áudios',
      'Duna 2 CDs',
      'Duna 5.1',
      'Duna DDP2.0',
      'Duna x2',
    ]))
  })

  it('rejects roman numeral / 4-digit title numbers when only in metadata', () => {
    const rocky = rankSearchResults([
      toResult({ name: 'Rocky.1976.1080p [4 Áudios]', verdict: 'other' }),
      toResult({ name: 'Rocky.IV.1985.1080p.BluRay', verdict: 'serve' }),
    ], { ...INTENT, title: 'Rocky IV', kind: 'movie' })
    expect(rocky.serve.map(r => r.title)).toEqual(['Rocky.IV.1985.1080p.BluRay'])
    expect(rocky.other.map(r => r.title)).toEqual(['Rocky.1976.1080p [4 Áudios]'])

    const blade = rankSearchResults([
      toResult({ name: 'Blade.Runner.2017.1080p [2049]', verdict: 'other' }),
      toResult({ name: 'Blade.Runner.2049.2017.1080p', verdict: 'serve' }),
    ], { ...INTENT, title: 'Blade Runner 2049', kind: 'movie' })
    expect(blade.serve.map(r => r.title)).toEqual(['Blade.Runner.2049.2017.1080p'])
    expect(blade.other.map(r => r.title)).toEqual(['Blade.Runner.2017.1080p [2049]'])
  })

  it('rejects TV episodes/seasons for movie requests and marks TV-only category uncertain', () => {
    const out = rankSearchResults([
      toResult({ name: 'Fargo.S01E01.1080p.BluRay.x264-DEMAND', verdict: 'other', categoryId: 5000, category: 'TV', seeds: 90 }),
      toResult({ name: 'Fargo.S01.1080p.WEB-DL', verdict: 'other', categoryId: 5000, category: 'TV' }),
      toResult({ name: 'Fargo.Episodio.01.1080p', verdict: 'other', categoryId: 5000, category: 'TV' }),
      toResult({ name: 'Fargo.1996.1080p.BluRay.x264', verdict: 'serve', categoryId: 2000, category: 'Movies', seeds: 15 }),
      toResult({ name: 'Fargo.1996.1080p.TVOnly', verdict: 'uncertain', categoryId: 5040, category: 'TV/HD' }),
    ], { ...INTENT, title: 'Fargo', kind: 'movie' })
    expect(out.serve.map(r => r.title)).toEqual(['Fargo.1996.1080p.BluRay.x264'])
    expect(out.uncertain.map(r => r.title)).toEqual(['Fargo.1996.1080p.TVOnly'])
    expect(out.uncertain[0].rank.reason).toBe('tvCategory')
    expect(out.other.map(r => r.title).sort()).toEqual([
      'Fargo.Episodio.01.1080p',
      'Fargo.S01.1080p.WEB-DL',
      'Fargo.S01E01.1080p.BluRay.x264-DEMAND',
    ])
  })

  it('never serves trailers, samples, extras, soundtracks or mediaKind audio', () => {
    const out = rankSearchResults([
      toResult({ name: 'Duna (2021)-trailer.mp4', verdict: 'other' }),
      toResult({ name: 'Duna.2021.1080p.sample.mkv', verdict: 'other' }),
      toResult({ name: 'Duna.2021.1080p.Extras.mkv', verdict: 'uncertain' }),
      toResult({ name: 'Dune (2021) [Original Motion Picture Soundtrack] [FLAC]', verdict: 'other', mediaKind: 'audio', categoryId: 3000 }),
      toResult({ name: 'Dune (2021) Soundtrack FLAC', verdict: 'uncertain', categoryId: 2000 }),
      toResult({ name: 'Duna.2021.flac', verdict: 'uncertain' }),
      toResult({ name: 'Duna.2021.1080p.BluRay', verdict: 'serve' }),
    ], { ...INTENT, title: 'Duna', aliases: ['Dune'], year: 2021, kind: 'movie' })
    expect(out.serve.map(r => r.title)).toEqual(['Duna.2021.1080p.BluRay'])
    expect(out.other.map(r => r.title)).toEqual(expect.arrayContaining([
      'Duna (2021)-trailer.mp4',
      'Duna.2021.1080p.sample.mkv',
      'Dune (2021) [Original Motion Picture Soundtrack] [FLAC]',
    ]))
    expect(out.uncertain.map(r => r.title)).toEqual(expect.arrayContaining([
      'Duna.2021.1080p.Extras.mkv',
      'Dune (2021) Soundtrack FLAC',
      'Duna.2021.flac',
    ]))
  })

  it('keeps titles whose own name contains extra words like Trailer or Extras', () => {
    const tpb = rankSearchResults([
      toResult({ name: 'Trailer.Park.Boys.2001.S01E01.1080p.mkv', verdict: 'serve', categoryId: 5000 }),
    ], { ...INTENT, title: 'Trailer Park Boys', year: 2001, kind: 'tv', season: 1, episode: 1 })
    expect(tpb.total.serve).toBe(1)

    const extras = rankSearchResults([
      toResult({ name: 'Extras.2005.S01E01.1080p.mkv', verdict: 'serve', categoryId: 5000 }),
    ], { ...INTENT, title: 'Extras', year: 2005, kind: 'tv', season: 1, episode: 1 })
    expect(extras.total.serve).toBe(1)
  })

  it('requires season evidence for episodes and uses the same effective season as the query', () => {
    const explicit = rankSearchResults([
      toResult({ name: 'Friends.1994.EP03.1080p.WEB-DL', verdict: 'uncertain', categoryId: 5000 }),
      toResult({ name: 'Friends.1994.S02E03.1080p.WEB-DL', verdict: 'serve', categoryId: 5000 }),
    ], { ...INTENT, title: 'Friends', year: 1994, kind: 'tv', season: 2, episode: 3 })
    expect(explicit.serve.map(r => r.title)).toEqual(['Friends.1994.S02E03.1080p.WEB-DL'])
    expect(explicit.uncertain.map(r => [r.title, r.rank.reason])).toEqual([['Friends.1994.EP03.1080p.WEB-DL', 'noSeason']])

    const implicit = rankSearchResults([
      toResult({ name: 'Friends.1994.S02E03.1080p.WEB-DL', verdict: 'other', categoryId: 5000 }),
      toResult({ name: 'Friends.1994.S01E03.1080p.WEB-DL', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'Friends.1994.EP03.1080p.WEB-DL', verdict: 'uncertain', categoryId: 5000 }),
    ], { ...INTENT, title: 'Friends', year: 1994, kind: 'tv', season: 0, episode: 3 })
    expect(implicit.serve.map(r => r.title)).toEqual(['Friends.1994.S01E03.1080p.WEB-DL'])
    expect(implicit.uncertain.map(r => [r.title, r.rank.reason])).toEqual([['Friends.1994.EP03.1080p.WEB-DL', 'noSeason']])
    expect(implicit.other.map(r => [r.title, r.rank.reason])).toEqual([['Friends.1994.S02E03.1080p.WEB-DL', 'season']])

    const mini = rankSearchResults([
      toResult({ name: 'Chernobyl.EP03.1080p.WEB-DL', verdict: 'uncertain', categoryId: 5000 }),
    ], { ...INTENT, title: 'Chernobyl', year: 2019, kind: 'tv', season: 0, episode: 3 })
    expect(mini.uncertain.map(r => [r.title, r.rank.reason])).toEqual([['Chernobyl.EP03.1080p.WEB-DL', 'noSeason']])
  })

  it('merges audio and resolution attributes per group before deciding the verdict regardless of order', () => {
    const dual = toResult({ id: 'same-dual', name: 'Dune.2021.1080p.DUAL.RU-EN', verdict: 'uncertain', tracker: 'A' })
    const plain = toResult({ id: 'same-dual', name: 'Dune.2021.1080p', verdict: 'serve', tracker: 'B' })
    for (const rows of [[dual, plain], [plain, dual]]) {
      const out = rankSearchResults(rows, { ...INTENT, title: 'Dune', year: 2021, kind: 'movie', audio: 'dubbed' })
      expect(out.total).toEqual({ serve: 0, uncertain: 1, other: 0 })
      expect(out.uncertain[0].rank.reason).toBe('dualDub')
      expect(out.uncertain[0].audioFlags?.dual).toBe(true)
    }

    const bare = toResult({ id: 'same-dub', name: 'Dune.2021', verdict: 'serve', tracker: 'A' })
    const dubbed = toResult({ id: 'same-dub', name: 'Dune.2021.1080p.DUBLADO', verdict: 'serve', tracker: 'B' })
    const r720 = toResult({ id: 'other-720', name: 'Dune.2021.720p.DUBLADO', verdict: 'serve', tracker: 'C', seeds: 99 })
    for (const rows of [[bare, dubbed, r720], [dubbed, bare, r720], [r720, bare, dubbed]]) {
      const out = rankSearchResults(rows, { ...INTENT, title: 'Dune', year: 2021, kind: 'movie', audio: 'dubbed' })
      expect(out.total.serve).toBe(2)
      expect(resultIdentity(out.serve[0])).toBe(hashOf('same-dub'))
      expect(out.serve[0].quality?.resolution).toBe('1080p')
      expect(out.serve[0].audioFlags?.dub).toBe(true)
    }

    const dualAndDub = [
      toResult({ id: 'both', name: 'Dune.2021.1080p.DUAL', verdict: 'uncertain', tracker: 'A' }),
      toResult({ id: 'both', name: 'Dune.2021.1080p.DUBLADO', verdict: 'serve', tracker: 'B' }),
    ]
    for (const rows of [dualAndDub, [...dualAndDub].reverse()]) {
      const out = rankSearchResults(rows, { ...INTENT, title: 'Dune', year: 2021, kind: 'movie', audio: 'dubbed' })
      expect(out.total).toEqual({ serve: 1, uncertain: 0, other: 0 })
      expect(out.serve[0].audioFlags?.dub).toBe(true)
      expect(out.serve[0].audioFlags?.dual).toBe(true)
    }
  })

  it('Filme recomendado como série', () => {
    const out = rankSearchResults([
      toResult({ name: 'Fargo.1996.1080p.BluRay.x264', verdict: 'uncertain', categoryId: 2000, category: 'Movies', seeds: 40 }),
      toResult({ name: 'Fargo.S01E01.1080p.BluRay.x264-DEMAND', verdict: 'serve', categoryId: 5000, category: 'TV', seeds: 5 }),
    ], { ...INTENT, title: 'Fargo', kind: 'tv' })
    expect(out.serve.map(r => r.title)).toEqual(['Fargo.S01E01.1080p.BluRay.x264-DEMAND'])
    expect(out.uncertain.map(r => r.title)).toEqual(['Fargo.1996.1080p.BluRay.x264'])
    expect(out.uncertain[0].rank.reason).toBe('movieCategory')

    // TV marks in the title stay serve even if miscategorized under Movies.
    const miscat = rankSearchResults([
      toResult({ name: 'Fargo.S01E01.1080p.BluRay.x264-DEMAND', verdict: 'serve', categoryId: 2000, category: 'Movies' }),
    ], { ...INTENT, title: 'Fargo', kind: 'tv' })
    expect(miscat.serve).toHaveLength(1)
  })

  it('Temporada completa escondida como episódio avulso', () => {
    const ruptura = rankSearchResults([
      toResult({ name: 'Ruptura S02E01-E10 2ª Temporada Completa 1080p WEB-DL DUAL', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'Ruptura S02 - Episódios 01 a 10 - Temporada Completa WEB-DL 1080p', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'Ruptura S02 Completa 1080p WEB-DL DUAL', verdict: 'serve', categoryId: 5000 }),
      toResult({ name: 'Ruptura S02E01-E10 1080p WEB-DL', verdict: 'uncertain', categoryId: 5000 }),
      toResult({ name: 'Ruptura S02E03 1080p WEB-DL', verdict: 'other', categoryId: 5000 }),
    ], { ...INTENT, title: 'Ruptura', aliases: ['Severance'], kind: 'tv', season: 2 })
    expect(ruptura.serve.map(r => [r.title, r.rank.complete]).sort((a, b) => String(a[0]).localeCompare(String(b[0])))).toEqual([
      ['Ruptura S02 - Episódios 01 a 10 - Temporada Completa WEB-DL 1080p', true],
      ['Ruptura S02 Completa 1080p WEB-DL DUAL', true],
      ['Ruptura S02E01-E10 2ª Temporada Completa 1080p WEB-DL DUAL', true],
    ])
    expect(ruptura.uncertain.map(r => r.title)).toEqual(['Ruptura S02E01-E10 1080p WEB-DL'])
    expect(ruptura.other.map(r => r.title)).toEqual(['Ruptura S02E03 1080p WEB-DL'])

    const tlou = rankSearchResults([
      toResult({ name: 'The.Last.of.Us.S01E01-E09.COMPLETE.1080p.HMAX.WEB-DL.DDP5.1.H.264', verdict: 'serve', categoryId: 5000 }),
    ], { ...INTENT, title: 'The Last of Us', kind: 'tv', season: 1 })
    expect(tlou.serve).toHaveLength(1)
    expect(tlou.serve[0].rank.complete).toBe(true)
  })

  it('Artigos confundem filmes diferentes', () => {
    const batman = rankSearchResults([
      toResult({ name: 'Batman.1989.1080p.BluRay.x264', verdict: 'uncertain', seeds: 40 }),
      toResult({ name: 'The.Batman.2022.1080p.BluRay.x264', verdict: 'serve', seeds: 5 }),
    ], { ...INTENT, title: 'The Batman', kind: 'movie' })
    expect(batman.serve.map(r => r.title)).toEqual(['The.Batman.2022.1080p.BluRay.x264'])
    expect(batman.uncertain.map(r => r.title)).toEqual(['Batman.1989.1080p.BluRay.x264'])
    expect(batman.uncertain[0].rank.reason).toBe('articleMismatch')

    const squad = rankSearchResults([
      toResult({ name: 'Suicide.Squad.2016.1080p.BluRay.x264', verdict: 'uncertain', seeds: 40 }),
      toResult({ name: 'The.Suicide.Squad.2021.1080p.BluRay.x264', verdict: 'serve', seeds: 5 }),
    ], { ...INTENT, title: 'The Suicide Squad', kind: 'movie' })
    expect(squad.serve.map(r => r.title)).toEqual(['The.Suicide.Squad.2021.1080p.BluRay.x264'])
    expect(squad.uncertain.map(r => r.title)).toEqual(['Suicide.Squad.2016.1080p.BluRay.x264'])

    const esquadrao = rankSearchResults([
      toResult({ name: 'Esquadrão Suicida (2016) 1080p BluRay DUAL', verdict: 'uncertain', seeds: 40 }),
      toResult({ name: 'O Esquadrão Suicida (2021) 1080p BluRay DUAL', verdict: 'serve', seeds: 5 }),
    ], { ...INTENT, title: 'O Esquadrão Suicida', kind: 'movie' })
    expect(esquadrao.serve.map(r => r.title)).toEqual(['O Esquadrão Suicida (2021) 1080p BluRay DUAL'])
    expect(esquadrao.uncertain.map(r => r.title)).toEqual(['Esquadrão Suicida (2016) 1080p BluRay DUAL'])

    // Without a competing release matching the article with a different year, keep Serve.
    const batmanSolo = rankSearchResults([
      toResult({ name: 'Batman.1989.1080p.BluRay.x264', verdict: 'serve', seeds: 40 }),
    ], { ...INTENT, title: 'Batman', kind: 'movie' })
    expect(batmanSolo.serve).toHaveLength(1)

    const matrixSolo = rankSearchResults([
      toResult({ name: 'Matrix.1999.1080p.BluRay.x264', verdict: 'serve', seeds: 40 }),
    ], { ...INTENT, title: 'The Matrix', kind: 'movie' })
    expect(matrixSolo.serve).toHaveLength(1)
  })

  it('Número legítimo do título descartado', () => {
    const duna2 = rankSearchResults([
      toResult({ name: 'Duna (Parte Dois) 2024 1080p WEB-DL DUAL', verdict: 'serve' }),
    ], { ...INTENT, title: 'Duna 2', aliases: ['Dune Part Two'], year: 2024, kind: 'movie' })
    expect(duna2.serve.map(r => r.title)).toEqual(['Duna (Parte Dois) 2024 1080p WEB-DL DUAL'])

    const chefao2 = rankSearchResults([
      toResult({ name: 'O Poderoso Chefão (Parte II) 1974 1080p BluRay Dublado', verdict: 'serve' }),
    ], { ...INTENT, title: 'O Poderoso Chefão 2', kind: 'movie' })
    expect(chefao2.serve.map(r => r.title)).toEqual(['O Poderoso Chefão (Parte II) 1974 1080p BluRay Dublado'])

    const starWars = rankSearchResults([
      toResult({ name: 'Star Wars Episódio 4 - Uma Nova Esperança (1977) 1080p BluRay Dublado', verdict: 'serve' }),
    ], { ...INTENT, title: 'Star Wars Episódio 4', year: 1977, kind: 'movie' })
    expect(starWars.serve.map(r => r.title)).toEqual(['Star Wars Episódio 4 - Uma Nova Esperança (1977) 1080p BluRay Dublado'])

    // "Duna (Parte Dois)" must NOT serve when asking for the first Duna without year.
    const duna1 = rankSearchResults([
      toResult({ name: 'Duna (Parte Dois) 2024 1080p WEB-DL DUAL', verdict: 'uncertain' }),
    ], { ...INTENT, title: 'Duna', kind: 'movie' })
    expect(duna1.serve).toHaveLength(0)
    expect(duna1.uncertain.map(r => r.title)).toEqual(['Duna (Parte Dois) 2024 1080p WEB-DL DUAL'])

    // Technical counts still do not count as sequel numbers.
    const tech = rankSearchResults([
      toResult({ name: 'Duna (2021) 1080p BluRay [2 Áudios]', verdict: 'other' }),
      toResult({ name: 'Duna (2021) 1080p BluRay (2 CDs)', verdict: 'other' }),
    ], { ...INTENT, title: 'Duna 2', kind: 'movie' })
    expect(tech.serve).toHaveLength(0)
    expect(tech.other).toHaveLength(2)
  })

  it('Livro e jogo classificados como vídeo correspondente', () => {
    const out = rankSearchResults([
      toResult({ name: 'Duna (Frank Herbert).epub', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna (Frank Herbert).mobi', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna (Frank Herbert).azw3', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna (Frank Herbert).pdf', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna.cbr', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna.cbz', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna (Frank Herbert)', verdict: 'other', categoryId: 7020, category: 'Books/EBook' }),
      toResult({ name: 'Duna 2021', id: 'duna-pc', verdict: 'other', categoryId: 4000, category: 'PC' }),
      toResult({ name: 'Duna 2021', id: 'duna-console', verdict: 'other', categoryId: 1000, category: 'Console' }),
      toResult({ name: 'Duna.iso [FitGirl Repack]', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'Duna.2021.1080p.BluRay', verdict: 'serve', categoryId: 2000 }),
      toResult({ name: 'Duna.2021.1080p.BluRay.REPACK.x264', verdict: 'serve', categoryId: 2000 }),
      { ...toResult({ name: 'Duna.2021.1080p.WEB-DL', id: 'priv-duna', hash: false, verdict: 'serve', categoryId: 2000 }), playable: false },
    ], { ...INTENT, title: 'Duna', kind: 'movie' })
    expect(out.serve.map(r => r.title).sort()).toEqual([
      'Duna.2021.1080p.BluRay',
      'Duna.2021.1080p.BluRay.REPACK.x264',
      'Duna.2021.1080p.WEB-DL',
    ])
    expect(out.other).toHaveLength(10)
    expect(out.other.every(r => r.rank.reason === 'book' || r.rank.reason === 'game')).toBe(true)

    const tlouGame = rankSearchResults([
      toResult({ name: 'The Last of Us Part I (v1.1.2.0 + DLCs) [FitGirl Repack]', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'The Last of Us Part I [DODI Repack]', verdict: 'other', categoryId: 2000 }),
      toResult({ name: 'The.Last.of.Us.S01E01.1080p.WEB-DL', verdict: 'serve', categoryId: 5000 }),
    ], { ...INTENT, title: 'The Last of Us', kind: 'tv' })
    expect(tlouGame.serve.map(r => r.title)).toEqual(['The.Last.of.Us.S01E01.1080p.WEB-DL'])
    expect(tlouGame.other.every(r => r.rank.reason === 'game')).toBe(true)
  })

  it('Teste não prova a prioridade de seeds disponíveis', () => {
    const out = rankSearchResults([
      toResult({ name: 'Dune.2021.1080p.BluRay', id: 'dead-1080', verdict: 'serve', seeds: 0, size: 1 * GB }),
      toResult({ name: 'Dune.2021.720p.BluRay', id: 'live-720', verdict: 'serve', seeds: 10, size: 2 * GB }),
    ], { ...INTENT, title: 'Dune', year: 2021, kind: 'movie' })
    expect(out.serve.map(r => resultIdentity(r))).toEqual([hashOf('live-720'), hashOf('dead-1080')])
  })
})

const ATTACK_ASKS: readonly Omit<Ask, 'first'>[] = [
  {
    about: 'Cidade de Deus 2002',
    intent: { title: 'Cidade de Deus', aliases: ['City of God'], year: 2002, kind: 'movie' },
    releases: [
      { name: 'Cidade.de.Deus.2002.1080p.BluRay.x264.DUBLADO.PORTAL', verdict: 'serve' },
      { name: 'City.of.God.2002.1080p.BluRay.DD5.1.x264-CHD', verdict: 'serve' },
      { name: 'Cidade.de.Deus.2002.1080p.Remasterizado.DUAL', verdict: 'serve' },
      { name: 'Cidade.de.Deus.A.Luta.Nao.Para.S01E01.2024.1080p.MAX.WEB-DL', verdict: 'other', categoryId: 5000 },
    ],
  },
  {
    about: 'Tropa de Elite 2 2010',
    intent: { title: 'Tropa de Elite 2', aliases: ['Elite Squad 2'], year: 2010, kind: 'movie' },
    releases: [
      { name: 'Tropa.de.Elite.2.2010.1080p.WEB-DL.NACIONAL', verdict: 'serve' },
      { name: 'Tropa.de.Elite.(Parte.2).2010.1080p.BluRay', verdict: 'serve' },
      { name: 'Tropa.de.Elite.2007.1080p.BluRay.NACIONAL', verdict: 'other' },
      { name: 'Tropa.de.Elite.2010.1080p.BluRay.[2.Áudios]', verdict: 'other' },
    ],
  },
  {
    about: 'O Auto da Compadecida 2000',
    intent: { title: 'O Auto da Compadecida', year: 2000, kind: 'movie' },
    releases: [
      { name: 'O.Auto.da.Compadecida.2000.1080p.WEB-DL.NACIONAL', verdict: 'serve' },
      { name: 'O.Auto.da.Compadecida.2.2024.1080p.WEB-DL', verdict: 'other' },
      { name: 'O.Auto.da.Compadecida.1999.S01E01.1080p', verdict: 'other', categoryId: 5000 },
    ],
  },
  {
    about: 'Ainda Estou Aqui 2024',
    intent: { title: 'Ainda Estou Aqui', aliases: ["I'm Still Here"], year: 2024, kind: 'movie' },
    releases: [
      { name: 'Ainda.Estou.Aqui.2024.1080p.WEB-DL.DUAL.5.1', verdict: 'serve' },
      { name: 'Im.Still.Here.2024.1080p.AMZN.WEB-DL.DDP5.1.H.264', verdict: 'serve' },
      { name: 'Ainda.Estou.Aqui.2024.epub', verdict: 'other' },
    ],
  },
  {
    about: '12 Homens e uma Sentença 1957',
    intent: { title: '12 Homens e uma Sentença', aliases: ['12 Angry Men'], year: 1957, kind: 'movie' },
    releases: [
      { name: '12.Angry.Men.1957.1080p.BluRay.x264', verdict: 'serve' },
      { name: '12.Homens.e.uma.Sentenca.1957.1080p.BluRay.DUB', verdict: 'serve' },
      { name: '12.Angry.Men.1997.1080p.WEB-DL', verdict: 'other' },
    ],
  },
  {
    about: '2001 Uma Odisseia no Espaço 1968',
    intent: { title: '2001: Uma Odisseia no Espaço', aliases: ['2001: A Space Odyssey'], year: 1968, kind: 'movie' },
    releases: [
      { name: '2001.A.Space.Odyssey.1968.2160p.UHD.BluRay.HDR', verdict: 'serve' },
      { name: '2001.Uma.Odisseia.no.Espaco.1968.1080p.BluRay.DUAL', verdict: 'serve' },
      { name: '2001.A.Space.Odyssey.1080p.BluRay', verdict: 'uncertain' },
    ],
  },
  {
    about: 'Onze Homens e um Segredo 2001',
    intent: { title: 'Onze Homens e um Segredo', aliases: ["Ocean's Eleven"], year: 2001, kind: 'movie' },
    releases: [
      { name: 'Oceans.Eleven.2001.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Oceans.Eleven.1960.1080p.BluRay.x264', verdict: 'other' },
      { name: 'Oceans.Twelve.2004.1080p.BluRay.x264', verdict: 'other' },
    ],
  },
  {
    about: 'Os Oito Odiados 2015',
    intent: { title: 'Os Oito Odiados', aliases: ['The Hateful Eight'], year: 2015, kind: 'movie' },
    releases: [
      { name: 'The.Hateful.Eight.2015.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Os.Oito.Odiados.2015.1080p.WEB-DL.DUAL', verdict: 'serve' },
      { name: 'The.Hateful.Eight.2015.1080p.REPACK.BluRay', verdict: 'serve' },
    ],
  },
  {
    about: 'Kill Bill 2 2004',
    intent: { title: 'Kill Bill 2', aliases: ['Kill Bill Vol 2'], year: 2004, kind: 'movie' },
    releases: [
      { name: 'Kill.Bill.Vol.2.2004.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Kill.Bill.(Vol. 2).2004.1080p.WEB-DL', verdict: 'serve' },
      { name: 'Kill.Bill.Vol.1.2003.1080p.BluRay.x264', verdict: 'other' },
    ],
  },
  {
    about: 'A Múmia sem ano (artigo)',
    intent: { title: 'A Múmia', aliases: ['The Mummy'], kind: 'movie' },
    releases: [
      { name: 'The.Mummy.1999.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'The.Mummy.2017.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Mummy.1932.1080p.BluRay.x264', verdict: 'uncertain' },
    ],
  },
  {
    about: 'Um Lugar Silencioso sem ano (artigo Um)',
    intent: { title: 'Um Lugar Silencioso', aliases: ['A Quiet Place'], kind: 'movie' },
    releases: [
      { name: 'Um.Lugar.Silencioso.2018.1080p.WEB-DL.DUAL', verdict: 'serve' },
      { name: 'A.Quiet.Place.2018.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Lugar.Silencioso.2020.1080p.WEB-DL', verdict: 'uncertain' },
      { name: 'A.Quiet.Place.Part.II.2020.1080p.WEB-DL', verdict: 'uncertain' },
    ],
  },
  {
    about: 'O Poderoso Chefão sem ano',
    intent: { title: 'O Poderoso Chefão', aliases: ['The Godfather'], kind: 'movie' },
    releases: [
      { name: 'O.Poderoso.Chefao.1972.1080p.BluRay.DUAL', verdict: 'serve' },
      { name: 'The.Godfather.1972.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'O Poderoso Chefão (Parte II) 1974 1080p BluRay', verdict: 'uncertain' },
    ],
  },
  {
    about: 'Suspiria 1977 (remake)',
    intent: { title: 'Suspiria', year: 1977, kind: 'movie' },
    releases: [
      { name: 'Suspiria.1977.1080p.BluRay.x264', verdict: 'serve' },
      { name: 'Suspiria.2018.1080p.WEB-DL.x264', verdict: 'other' },
    ],
  },
  {
    about: 'Band of Brothers S01 (minissérie)',
    intent: { title: 'Band of Brothers', year: 2001, kind: 'tv', season: 1 },
    releases: [
      { name: 'Band.of.Brothers.S01E01-E10.COMPLETE.1080p.BluRay.x264', verdict: 'serve', categoryId: 5000 },
      { name: 'Band.of.Brothers.S01E01-E10.1080p.BluRay.x264', verdict: 'uncertain', categoryId: 5000 },
      { name: 'Band.of.Brothers.2001.1080p.BluRay.x264', verdict: 'uncertain', categoryId: 5000 },
      { name: 'Band.of.Brothers.S01E05.1080p.BluRay.x264', verdict: 'other', categoryId: 5000 },
    ],
  },
  {
    about: 'O Gambito da Rainha S01 (minissérie)',
    intent: { title: 'O Gambito da Rainha', aliases: ["The Queen's Gambit"], year: 2020, kind: 'tv', season: 1 },
    releases: [
      { name: 'The.Queens.Gambit.S01.COMPLETE.1080p.NF.WEB-DL', verdict: 'serve', categoryId: 5000 },
      { name: 'O Gambito da Rainha S01E01-E07 Completa 1080p NF WEB-DL DUAL', verdict: 'serve', categoryId: 5000 },
      { name: 'O Gambito da Rainha S01 - Episódios 01 a 07 - Completa 1080p', verdict: 'serve', categoryId: 5000 },
      { name: 'O Gambito da Rainha S01E01-E07 1080p WEB-DL', verdict: 'uncertain', categoryId: 5000 },
      { name: 'O.Gambito.da.Rainha.2020.S01E03.1080p.NF.WEB-DL', verdict: 'other', categoryId: 5000 },
      { name: 'The.Queens.Gambit.2020.mobi', verdict: 'other', categoryId: 5000 },
    ],
  },
  {
    about: 'Attack on Titan S01E05 (anime)',
    intent: { title: 'Attack on Titan', aliases: ['Shingeki no Kyojin'], year: 2013, kind: 'tv', season: 1, episode: 5 },
    releases: [
      { name: '[Erai-raws] Attack on Titan S01E05 [1080p][HEVC].mkv', verdict: 'serve', categoryId: 5070 },
      { name: '[Judas] Shingeki no Kyojin - S01E05 [1080p][HEVC].mkv', verdict: 'serve', categoryId: 5070 },
      { name: '[SubsPlease] Shingeki no Kyojin - 05 (1080p) [ABCDEF12].mkv', verdict: 'uncertain', categoryId: 5070 },
      { name: '[SubsPlease] Shingeki no Kyojin - 06 (1080p) [12345678].mkv', verdict: 'other', categoryId: 5070 },
    ],
  },
  {
    about: 'Cowboy Bebop (anime)',
    intent: { title: 'Cowboy Bebop', year: 1998, kind: 'tv' },
    releases: [
      { name: 'Cowboy.Bebop.1998.S01.COMPLETE.1080p.BluRay.x264', verdict: 'serve', categoryId: 5070 },
      { name: 'Cowboy.Bebop.2021.S01.1080p.NF.WEB-DL', verdict: 'serve', categoryId: 5000 },
      { name: 'Cowboy.Bebop.OST.FLAC', verdict: 'other', categoryId: 3000 },
      { name: 'Cowboy.Bebop.Vol.1.cbz', verdict: 'other', categoryId: 7030 },
    ],
  },
  {
    about: 'Dark 2017 (série vs filme)',
    intent: { title: 'Dark', year: 2017, kind: 'tv' },
    releases: [
      { name: 'Dark.2017.S01.COMPLETE.1080p.NF.WEB-DL', verdict: 'serve', categoryId: 5000 },
      { name: 'Dark.2015.1080p.BluRay.x264', verdict: 'other', categoryId: 2000 },
      { name: 'Dark.1080p.BluRay.x264', verdict: 'uncertain', categoryId: 2000 },
    ],
  },
  {
    about: '9-1-1 2018 S01E01',
    intent: { title: '9-1-1', year: 2018, kind: 'tv', season: 1, episode: 1 },
    releases: [
      { name: '9-1-1.S01E01.1080p.WEB-DL.DD5.1.H264', verdict: 'serve', categoryId: 5000 },
      { name: '9.1.1.2018.S01E01.1080p.WEB-DL', verdict: 'serve', categoryId: 5000 },
    ],
  },
  {
    about: 'Cyberpunk Edgerunners (jogo vs anime)',
    intent: { title: 'Cyberpunk: Edgerunners', aliases: ['Cyberpunk'], year: 2022, kind: 'tv' },
    releases: [
      { name: 'Cyberpunk.Edgerunners.S01.COMPLETE.1080p.NF.WEB-DL', verdict: 'serve', categoryId: 5070 },
      { name: 'Cyberpunk.2077.v2.1.DLC.iso', verdict: 'other', categoryId: 4050 },
      { name: 'Cyberpunk.Edgerunners.2022.DODI.Repack', verdict: 'other', categoryId: 2000 },
    ],
  },
  {
    about: 'As Branquelas 2004',
    intent: { title: 'As Branquelas', aliases: ['White Chicks'], year: 2004, kind: 'movie' },
    releases: [
      { name: 'As.Branquelas.2004.1080p.BluRay.DUAL', verdict: 'serve' },
      { name: 'White.Chicks.2004.1080p.WEB-DL.DDP5.1', verdict: 'serve' },
      { name: 'As.Branquelas.2004.azw3', verdict: 'other', categoryId: 7020 },
    ],
  },
  {
    about: 'Fallout 2024 S01 (jogo vs série + REPACK)',
    intent: { title: 'Fallout', year: 2024, kind: 'tv', season: 1 },
    releases: [
      { name: 'Fallout.2024.S01E01-E08.COMPLETE.2160p.AMZN.WEB-DL', verdict: 'serve', categoryId: 5000 },
      { name: 'Fallout.2024.S01.1080p.BluRay.REPACK.x264', verdict: 'serve', categoryId: 5000 },
      { name: 'Fallout.2024.S01E01.1080p.AMZN.WEB-DL', verdict: 'other', categoryId: 5000 },
      { name: 'Fallout.4.Game.of.the.Year.Edition.FitGirl.Repack', verdict: 'other', categoryId: 4050 },
    ],
  },
]

describe('adversarial table: 40+ varied real release names', () => {
  it.each(ATTACK_ASKS.map((ask, i) => [ask.about, i] as const))('%s', (_about, i) => {
    const ask = ATTACK_ASKS[i]
    const out = run({ ...ask, first: '' })
    const sections = sectionsOf(out)
    for (const rel of ask.releases) {
      expect(sections[identityOfRelease(rel)], rel.name).toBe(rel.verdict)
    }
  })

  it('adds at least 40 distinct release names', () => {
    const names = new Set(ATTACK_ASKS.flatMap(ask => ask.releases.map(r => r.name)))
    expect(names.size).toBeGreaterThanOrEqual(40)
  })
})

describe('names a rule meant for another case used to hide', () => {
  const TV = { categoryId: 5000 }
  const only = (intent: Partial<RankIntent>, name: string) => run({ about: '', intent, releases: [{ name, verdict: 'serve', ...TV }], first: '' })

  it.each([
    ['The 100', { season: 1, episode: 1 }, 'The.100.S01E01.1080p.WEB-DL'],
    ['The 100', { season: 1 }, 'The.100.S01.COMPLETE.1080p.BluRay.x264'],
    ['The One', { season: 1 }, 'The.One.S01.COMPLETE.1080p.NF.WEB-DL'],
    ['The Empress', { season: 1 }, 'The.Empress.S01.COMPLETE.1080p.NF.WEB-DL'],
    ['The Empress', { season: 1, year: 2022 }, 'The.Empress.2022.S01.COMPLETE.1080p.NF.WEB-DL'],
    ['Ruptura', { season: 2 }, 'Ruptura S02E01 a E10 2ª Temporada Completa 1080p WEB-DL DUAL'],
    ['Ruptura', { season: 2 }, 'Ruptura S02E01–E10 2ª Temporada Completa 1080p WEB-DL DUAL'],
    ['Ruptura', { season: 2 }, 'Ruptura S02E01– E10 2ª Temporada Completa 1080p WEB-DL DUAL'],
    ['Ruptura', { season: 2 }, 'Ruptura S02 Completa – 10 de 10 episódios 1080p WEB-DL'],
    ['Ruptura', { season: 2 }, 'Ruptura S02 Completa — 10 Arquivos 1080p WEB-DL'],
  ] as const)('%s %o takes %s', (title, ask, name) => {
    expect(only({ title, kind: 'tv', ...ask }, name).serve).toHaveLength(1)
  })

  it('still refuses another number, a game and a lone episode', () => {
    expect(only({ title: 'The 100', kind: 'tv', season: 1 }, 'The.200.S01.1080p.WEB-DL').other).toHaveLength(1)
    expect(only({ title: 'The 100', kind: 'tv', season: 1 }, 'The.Top.100.S01.1080p.WEB-DL').other).toHaveLength(1)
    expect(only({ title: 'The Empress', kind: 'tv' }, 'The.Empress.FitGirl.Repack').other).toHaveLength(1)
    expect(only({ title: 'Fallout', kind: 'tv' }, 'Fallout.4-EMPRESS').other).toHaveLength(1)
    expect(only({ title: 'Ruptura', kind: 'tv', season: 2 }, 'Ruptura S02E01 a Completa 1080p').other).toHaveLength(1)
  })

  it.each([
    ['The Office', 2001, 'The.Office.UK.2001.S01E01.1080p', 'The.Office.US.2005.S01E01.1080p', { season: 1, episode: 1 }],
    ['The Office', 2001, 'The.Office.UK.2001.S01E01.1080p', 'The.Office.US.S01E01.1080p.BluRay.x264', { season: 1, episode: 1 }],
    ['The Office', 2001, 'The.Office.UK.2001.S02E03.1080p', 'The.Office.US.2005.S02E03.1080p', { season: 2, episode: 3 }],
    ['Cowboy Bebop', 1998, 'Cowboy.Bebop.1998.S01.1080p.BluRay', 'Cowboy.Bebop.2021.S01.1080p.NF.WEB-DL', { season: 1 }],
  ] as const)('%s of %i comes before its remake, whatever the seeds', (title, year, right, wrong, ask) => {
    const out = run({ about: '', intent: { title, year, kind: 'tv', ...ask }, first: '', releases: [
      { name: wrong, verdict: 'serve', seeds: 40, ...TV }, { name: right, verdict: 'serve', seeds: 5, ...TV },
    ] })
    expect(out.serve[0].title).toBe(right)
  })

  it('prefers a live torrent without the year to a dead one that states it', () => {
    const out = run({ about: '', intent: { title: 'Ruptura', year: 2022, kind: 'tv', season: 1 }, first: '', releases: [
      { name: 'Ruptura.2022.S01.1080p.WEB-DL', verdict: 'serve', seeds: 0, ...TV },
      { name: 'Ruptura.S01.1080p.WEB-DL', verdict: 'serve', seeds: 30, ...TV },
    ] })
    expect(out.serve[0].title).toBe('Ruptura.S01.1080p.WEB-DL')
  })

  it.each(['-', '–', '—'])('tells a season from one episode of it: %s', dash => {
    const out = run({ about: '', intent: { title: 'Friends', kind: 'tv', season: 2 }, first: '', releases: [
      { name: `Friends S02 ${dash} 05 [1080p].mkv`, verdict: 'other', seeds: 40, ...TV },
      { name: 'Friends S02 Completa 1080p', verdict: 'serve', seeds: 5, ...TV },
      { name: `Friends S02 ${dash} Episódio 10 de 10 [1080p].mkv`, verdict: 'other', seeds: 40, ...TV },
      { name: `Friends S02 Completa ${dash} 01 a 10 [1080p]`, verdict: 'serve', seeds: 3, ...TV },
      { name: `Friends S01${dash}S10 Complete 1080p`, verdict: 'uncertain', ...TV },
      { name: `Friends S02 ${dash} 1 a 10 episódios [1080p]`, verdict: 'uncertain', seeds: 40, ...TV },
    ] })
    const titles = (list: readonly { title: string }[]) => list.map(r => r.title).sort()
    expect(titles(out.serve)).toEqual([`Friends S02 Completa ${dash} 01 a 10 [1080p]`, 'Friends S02 Completa 1080p'].sort())
    expect(titles(out.uncertain)).toEqual([`Friends S01${dash}S10 Complete 1080p`, `Friends S02 ${dash} 1 a 10 episódios [1080p]`].sort())
    expect(titles(out.other)).toEqual([`Friends S02 ${dash} 05 [1080p].mkv`, `Friends S02 ${dash} Episódio 10 de 10 [1080p].mkv`].sort())
  })

  it('prefers the asked premiere when no season was asked', () => {
    const out = run({ about: '', intent: { title: 'The Office', year: 2001, kind: 'tv' }, first: '', releases: [
      { name: 'The.Office.US.S01E01.1080p.BluRay.x264', verdict: 'serve', seeds: 40, ...TV },
      { name: 'The.Office.UK.2001.S01E01.1080p', verdict: 'serve', seeds: 5, ...TV },
    ] })
    expect(out.serve[0].title).toBe('The.Office.UK.2001.S01E01.1080p')
  })

  it('does not favour later seasons when the whole series was asked', () => {
    const out = run({ about: '', intent: { title: 'Friends', year: 1994, kind: 'tv' }, first: '', releases: [
      { name: 'Friends.S02.COMPLETE.720p.WEB-DL', verdict: 'serve', seeds: 1, ...TV },
      { name: 'Friends.S01.COMPLETE.1080p.BluRay', verdict: 'serve', seeds: 100, ...TV },
    ] })
    expect(out.serve[0].title).toBe('Friends.S01.COMPLETE.1080p.BluRay')
  })

  it('never doubts the asked year because of an article', () => {
    const intent: Partial<RankIntent> = { title: 'The Flash', aliases: ['Flash'], year: 1990, kind: 'tv', season: 1, episode: 1 }
    const out = run({ about: '', intent, first: '', releases: [
      { name: 'Flash.1990.S01E01.1080p', verdict: 'serve', seeds: 5, ...TV },
      { name: 'The.Flash.2014.S01E01.1080p', verdict: 'serve', seeds: 40, ...TV },
    ] })
    expect(out.serve[0].title).toBe('Flash.1990.S01E01.1080p')
  })

  it('takes the year of a later season as it is', () => {
    const out = run({ about: '', intent: { title: 'Ruptura', year: 2022, kind: 'tv', season: 2 }, first: '', releases: [
      { name: 'Ruptura.S02.2025.1080p.WEB-DL', verdict: 'serve', seeds: 40, ...TV },
      { name: 'Ruptura.S02.1080p.WEB-DL', verdict: 'serve', seeds: 5, ...TV },
    ] })
    expect(out.serve[0].title).toBe('Ruptura.S02.2025.1080p.WEB-DL')
  })

  it('doubts a film that matches only an alias when the asked title has a rival', () => {
    const out = run({ about: '', intent: { title: 'The Batman', aliases: ['Batman'], kind: 'movie' }, first: '', releases: [
      { name: 'Batman.1989.1080p.BluRay.x264', verdict: 'uncertain', seeds: 40 },
      { name: 'The.Batman.2022.1080p.BluRay.x264', verdict: 'serve', seeds: 5 },
    ] })
    expect(out.serve.map(r => r.title)).toEqual(['The.Batman.2022.1080p.BluRay.x264'])
    expect(out.uncertain.map(r => r.title)).toEqual(['Batman.1989.1080p.BluRay.x264'])
  })
})

describe('every way of writing which episodes a name holds', () => {
  const pad = (n: number) => String(n).padStart(2, '0')
  const ONE = [
    (n: number) => pad(n), (n: number) => `${pad(n)} de 12`, (n: number) => `${pad(n)}/12`,
    (n: number) => `Episódio ${n}`, (n: number) => `Episódio ${pad(n)} de ${pad(n)}`, (n: number) => `Ep. ${pad(n)}`, (n: number) => `E${pad(n)}`,
  ]
  const RANGE = [
    (a: number, b: number) => `${pad(a)} a ${pad(b)}`, (a: number, b: number) => `${pad(a)}-${pad(b)}`, (a: number, b: number) => `${pad(a)} ao ${pad(b)}`,
    (a: number, b: number) => `${a} a ${b} episódios`, (a: number, b: number) => `${pad(a)}-${pad(b)} Episodes`,
    (a: number, b: number) => `Episódios ${a} a ${b}`, (a: number, b: number) => `Eps ${pad(a)}-${pad(b)}`,
    (a: number, b: number) => `E${pad(a)} a E${pad(b)}`, (a: number, b: number) => `E${pad(a)} ao E${pad(b)}`, (a: number, b: number) => `E${pad(a)}-E${pad(b)}`, (a: number, b: number) => `E${pad(a)}-${pad(b)}`,
  ]
  const ALL = ['', '10 episódios', '10 de 10 episódios', '10/10', '10 Eps', '10 arquivos', '2 CDs', 'Dual Áudio 5.1', '720p 10bit']
  const SEASONS = ['S02', '2ª Temporada', 'Temporada 2', 'Season 2']
  const DASHES = ['-', '–', '—']
  const section = (name: string, episode: number): RankVerdict | undefined => {
    const out = run({ about: '', intent: { title: 'Friends', kind: 'tv', season: 2, episode }, first: '', releases: [{ name, verdict: 'serve', categoryId: 5000 }] })
    return (['serve', 'uncertain', 'other'] as const).find(v => out.total[v] === 1)
  }
  const names = (tail: string, whole = '') => SEASONS.flatMap(s => DASHES.map(d => `Friends ${s}${whole} ${d} ${tail} [1080p]`))

  it('one episode is never the season, nor another episode', () => {
    for (const form of ONE) for (const n of [1, 5, 10]) for (const name of names(form(n))) {
      expect(section(name, 0), name).toBe('other')
      expect(section(name, n), name).not.toBe('other')
      expect(section(name, n + 1), name).toBe('other')
    }
  })

  it('a range holds only what is in it, and is the season only when it says so', () => {
    const check = (name: string, a: number, b: number) => {
      expect(section(name, 0), name).toBe('uncertain')
      for (const inside of [a, a + 1, b]) expect(section(name, inside), `${name} E${inside}`).not.toBe('other')
      for (const outside of [a - 1, b + 1].filter(n => n > 0)) expect(section(name, outside), `${name} E${outside}`).toBe('other')
    }
    for (const form of RANGE) {
      names(form(1, 10)).forEach(name => check(name, 1, 10))
      names(form(6, 10)).forEach(name => check(name, 6, 10))
      names(form(1, 10), ' Completa').forEach(name => expect(section(name, 0), name).toBe('serve'))
    }
  })

  it.each([
    '[01-10]', '(01-10)', '01-10', '01 - 10', '(06 - 10 episódios)', '[06 - 10 eps]', '1 a 10', '1~10', '01_10', '[05]', '[05 de 12]', 'Parte 1', 'Disco 2', 'Vol. 3',
    'Vol1', 'Volume1', 'Part1', 'Pt1', 'Parte01', 'Disc2', 'CD1',
  ])('a number nobody explains never makes a whole season: S02 %s', tail => {
    const part = `Friends S02 ${tail} [1080p]`
    const whole = 'Friends S02 Completa [1080p]'
    const out = run({ about: '', intent: { title: 'Friends', kind: 'tv', season: 2 }, first: '', releases: [
      { name: part, verdict: 'uncertain', seeds: 40, categoryId: 5000 }, { name: whole, verdict: 'serve', seeds: 5, categoryId: 5000 },
    ] })
    expect(out.serve.map(r => r.title)).toEqual([whole])
  })

  it.each([
    ['The 100', 'The.100.S02.1080p.BluRay.x264'], ['24', '24.S02.1080p.WEB-DL.DDP5.1.H.264-GRP'], ['9-1-1', '9-1-1.S02.2160p.HDR10.10bit.x265'],
    ['Friends', 'Friends.S02.1995.720p.BluRay.AAC2.0.x264'], ['Friends', 'Friends 2ª Temporada 24 Episódios Dual Áudio 5.1 1080p'],
    ['Friends', 'Friends.S02.1080p.AMZN.WEB-DL.DD+5.1.H.264'], ['Friends', 'Friends S02 1080p 12.5 GB 10 bits'], ['Friends', 'Friends S02 1080p 23.976fps'],
  ])('the numbers of the title and of the format change nothing: %s, %s', (title, name) => {
    const out = run({ about: '', intent: { title, kind: 'tv', season: 2 }, first: '', releases: [{ name, verdict: 'serve', categoryId: 5000 }] })
    expect(out.serve).toHaveLength(1)
  })

  it('a count is the whole season', () => {
    for (const tail of ALL) for (const name of names(tail)) {
      expect(section(name, 0), name).toBe('serve')
      expect(section(name, 7), name).toBe('uncertain')
    }
  })
})

describe('what one name proves is not lost beside another', () => {
  const tv = (name: string, seeds: number, more: Partial<Release> = {}): Release => ({ name, verdict: 'serve', seeds, categoryId: 5000, ...more })
  const permutations = <T,>(list: T[]): T[][] => (list.length < 2 ? [list]
    : list.flatMap((x, i) => permutations(list.filter((_, j) => j !== i)).map(rest => [x, ...rest])))
  const firsts = (intent: Partial<RankIntent>, releases: Release[]) =>
    permutations(releases).map(list => run({ about: '', intent: { kind: 'tv', ...intent }, first: '', releases: list }).serve[0]?.title)
  const allAre = (list: (string | undefined)[], title: string) => expect(new Set(list)).toEqual(new Set([title]))

  it.each(['[01-09]', '[01]', '[09]', '[1-9]', 'Part 1', 'Part1', '01 - 09'])('a title number excuses only itself: 9-1-1 S02 %s', tail => {
    allAre(firsts({ title: '9-1-1', season: 2 }, [tv(`9-1-1 S02 ${tail} [1080p]`, 40), tv('9-1-1.S02.COMPLETE.1080p.WEB-DL', 5)]), '9-1-1.S02.COMPLETE.1080p.WEB-DL')
  })

  it('a volume is not the season, not even a complete one', () => {
    allAre(firsts({ title: 'Stranger Things', season: 4 }, [
      tv('Stranger.Things.S04.Vol1.1080p.NF.WEB-DL', 40, { size: 12 * GB }), tv('Stranger.Things.S04.Vol.2.COMPLETE.1080p.NF.WEB-DL', 45, { size: 8 * GB }),
      tv('Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL', 50, { size: 16 * GB }),
    ]), 'Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL')
  })

  it.each(['[01-10]', '- 01 a 10', 'E01-E10', 'Vol1'])('a plain name does not hide that the same torrent is a part: %s', tail => {
    allAre(firsts({ title: 'Friends', season: 2 }, [
      tv('Friends S02 Completa [1080p]', 50, { size: 16 * GB }),
      tv(`Friends S02 ${tail} [1080p]`, 40, { id: 'b', size: 8 * GB }), tv('Friends S02 [1080p]', 10, { id: 'b', size: 8 * GB }),
    ]), 'Friends S02 Completa [1080p]')
  })

  it('an episode asked for is still served when another name leaves it unmarked', () => {
    allAre(firsts({ title: 'Friends', season: 2, episode: 3 }, [
      tv('Friends S02 - 03 [1080p]', 40, { id: 'b' }), tv('Friends.S02E03.1080p', 10, { id: 'b' }),
    ]), 'Friends.S02E03.1080p')
  })

  it('every way of naming a part, in every season form, is a part', () => {
    const parts = [
      'Part 1', 'Part.2', 'Part2', 'Part 2 of 2', 'Part.2.of.2', 'Parte 2 de 2', 'Part 2/2', 'Parte 1', 'Pt.1', 'Pt1', 'Part II', 'Part.II', 'Vol.II', 'Vol II', 'Volume Two', 'Parte Dois',
      'Vol 1', 'Vol.2', 'Vol1', 'Volume 2', 'Disc 1', 'Disco 2', 'Disc1', 'CD1', 'CD 2', 'DVD1', 'DVD2', 'DVD3', 'DVD4', 'DVD01', 'DVD04', 'DVD-1', 'DVD 02', 'DVD 1', 'DVD.2', 'DVD 1 de 4', 'Pt 2', 'Pt.10', '1ª Parte', '2nd Part', 'Primeira Parte', 'Final Part', 'Segunda Metade',
    ]
    for (const season of ['S04', 'Season 4', '4ª Temporada', 'Temporada 4']) for (const part of parts) for (const shape of [`${season} ${part}`, `${season} - ${part}`, `${season} [${part}]`, `${season} ${part} COMPLETE`]) {
      const name = `Stranger Things ${shape} 1080p NF WEB-DL`
      const out = run({ about: '', intent: { title: 'Stranger Things', kind: 'tv', season: 4 }, first: '', releases: [
        tv(name, 40, { size: 8 * GB }), tv('Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL', 50, { size: 16 * GB }),
      ] })
      expect(out.serve.map(r => r.title), name).toEqual(['Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL'])
    }
  })

  it.each([
    'Stranger.Things.S04.1080p.WEB-DL.PT-BR.5.1', 'Stranger Things S04 PT 5.1 1080p', 'Stranger Things S04 DVD9', 'Stranger Things S04 2 CDs', 'Stranger Things 4ª Temporada - 9 Episódios',
    'Stranger Things Temporada 4 - 9 Episódios', 'Stranger.Things.S04.DVDRip.x264', 'Stranger.Things.S04.DVD5', 'Stranger.Things.S04.COMPLETE.NTSC.DVD-5', 'Stranger.Things.S04.NTSC.DVD-5', 'Stranger.Things.S04.NTSC.DVD-9', 'Stranger.Things.S04.COMPLETE.NTSC.DVD-9', 'Stranger.Things.S04.NTSC.DVD', 'Stranger.Things.S04.DVD.480p',
    'Stranger Things S04 Completa PT 10 bits 1080p', 'Stranger Things S04 1080p WEB-DL PT 10-bit', 'Stranger Things S04 PT 2 Áudios 1080p', 'Stranger Things S04 PT 24 Episódios 1080p',
    'Stranger Things S04 PT 2 legendas', 'Stranger Things S04 PT 16 GB', 'Stranger.Things.S04.PT.2.0', 'Stranger Things S04 PT 6ch', 'Stranger Things S04 PT 60 fps',
  ])('is not taken for a part: %s', name => {
    expect(run({ about: '', intent: { title: 'Stranger Things', kind: 'tv', season: 4 }, first: '', releases: [tv(name, 40)] }).serve).toHaveLength(1)
  })

  it.each([
    'Severance S02 - 10 de 10 - Cold Harbor 1080p WEB-DL.mkv', 'Severance S02 - 10 of 10 - Cold Harbor 1080p WEB-DL.mkv', 'Severance S02 – 10 de 10 – Cold Harbor 1080p WEB-DL', 'Severance S02 10 de 10 1080p WEB-DL.mkv',
    'Severance S02 - 10 de 10 - A Rainha Negra 1080p WEB-DL', 'Severance S02 - 8 de 8 - O Paraíso 1080p', 'Severance S02 — 10/10 — Água 1080p', 'Severance.S02.10.of.10.Cold.Harbor.1080p.WEB-DL', 'Severance S02 - 10 de 10 - Legacy 1080p', 'Severance S02 - 10 de 10 - Full Circle',
  ])('the last episode never beats the season: %s', name => {
    allAre(firsts({ title: 'Severance', season: 2 }, [tv(name, 40), tv('Severance.S02.COMPLETE.1080p.WEB-DL', 5)]), 'Severance.S02.COMPLETE.1080p.WEB-DL')
    expect(run({ about: '', intent: { title: 'Severance', kind: 'tv', season: 2 }, first: '', releases: [tv(name, 40)] }).serve).toHaveLength(0)
  })

  it.each(['Severance S02 - 1-8 de 8', 'Severance S02 - 1-8 de 8 episódios 1080p', 'Severance S02 - 1 a 8/8', 'Severance S02 - 01-08 de 08', 'Severance S02E01-08 de 08', 'Severance S02 - 1 - 8+ WEB-DL'])('a range is found among the loose episodes of the season: %s', name => {
    const loose = Array.from({ length: 12 }, (_, i) => tv(`Severance.S02E${String(i + 1).padStart(2, '0')}.1080p.WEB-DL`, 90))
    const got = run({ about: '', intent: { title: 'Severance', kind: 'tv', season: 2 }, first: '', releases: [...loose, tv(name, 5)] })
    expect(got.uncertain.map(r => [r.title, r.rank.reason])).toEqual([[name, 'episodeRange']])
    expect(got.other.every(r => r.rank.reason === 'loneEpisode')).toBe(true)
  })

  it.each(['Severance S02 - 1-8 de 8', 'Severance S02E01-08 de 08', 'Severance S02 - Episódios 01 a 08+ Extras'])('a range keeps its end for the sources too: %s', name => {
    const ask = (episode: number) => run({ about: '', intent: { title: 'Severance', kind: 'tv', season: 2, episode }, first: '', releases: [tv(name, 40)] })
    expect(ask(5).other).toHaveLength(0)
    expect(ask(9).other).toHaveLength(1)
  })

  it.each(['Severance S02 - Cold Harbor 1080p WEB-DL', 'Severance 2ª Temp. - Cold Harbor 1080p', 'Severance 2nd Season - Cold Harbor 1080p', 'Severance 2ª Temporada - Cold Harbor 1080p', 'Severance S02 - Derradeiro Capítulo 1080p WEB-DL', 'Severance S02 - 05v2 (1080p) [ABCD1234].mkv', 'Severance S02 ITA ENG 1080p WEB-DL'])('words nobody knows after the season never beat a clear pack: %s', name => {
    const intent = { title: 'Severance', kind: 'tv' as const, season: 2 }
    for (const seeds of [0, 1, 5]) {
      const pack = tv('Severance.S02.1080p.WEB-DL', seeds)
      for (const releases of [[tv(name, 400), pack], [pack, tv(name, 400)]]) {
        expect(run({ about: '', intent, first: '', releases }).serve[0].title).toBe('Severance.S02.1080p.WEB-DL')
      }
    }
  })

  it.each([
    'Severance S02 - 10 de 10 - A Rainha Negra 1080p WEB-DL', 'Severance S02 - [10 de 10] - Cold Harbor 1080p WEB-DL', 'Severance S02 - 10 de 10 (Cold Harbor)', 'Severance S02 - 10 de 10: Cold Harbor',
    'Severance S02 - 10 de 10 - “Cold Harbor”', 'Severance S02 (10/10) [Cold Harbor]',
    'Severance S02 - Episódio Final - Cold Harbor 1080p', 'Severance S02 Último Episódio 1080p', 'Severance S02 Season Finale 1080p', 'Severance S02 - Ep. Final - Cold Harbor 1080p', 'Severance S02 - Final de Temporada - Cold Harbor', 'Severance S02 - Episódio Final Completo - Cold Harbor', 'Severance S02 Cold Harbor [10 de 10]', 'Severance S02 - Cold Harbor 1080p - 10/10',
  ])('may be the last episode, and is left in doubt: %s', name => {
    const got = run({ about: '', intent: { title: 'Severance', kind: 'tv', season: 2 }, first: '', releases: [tv(name, 40)] })
    expect(got.uncertain).toHaveLength(1)
    expect(got.uncertain[0].rank.reason).toBe('maybeEpisode')
  })

  it.each([
    'Severance S02 Completa – 10 de 10 – PTBR 1080p', 'Severance S02 Completa – 10/10 – Full HD', 'Severance S02 – 10 de 10 – Pack Completo', 'Severance S02 – 10 de 10 – ATVP WEB-DL', 'Severance S02 – 10 de 10 – Netflix', 'Severance S02 – 10 de 10 – PTBR 1080p',
    'Severance S02 10/10 1080p WEB-DL', 'Severance S02 1080p WEB-DL H.264-NTb [10/10]', 'Severance S02 Dublado [10/10]', 'Severance 2ª Temporada [10/10] 1080p', 'Severance S02 Completa com Episódio Final', 'Severance S02 – 10 de 10 – Dual Áudio 5.1', 'Severance S02 10 de 10 episódios WEB-DL', 'Severance S02 [10/10] [1080p]',
  ])('all the episodes are the season: %s', name => {
    expect(run({ about: '', intent: { title: 'Severance', kind: 'tv', season: 2 }, first: '', releases: [tv(name, 40)] }).serve).toHaveLength(1)
  })

  it('a dotted title excuses only itself, whatever the range', () => {
    for (const prefix of ['', '[GROUP] ', '[WEB-DL] ', '(Pack) ', '[A][B].', 'www.site.com - ', ' ']) for (const title of ['9.1.1', '9-1-1', '9 1 1']) for (const range of ['[1-9]', '[01-09]', '[1]', '[9]', '1-9', '1 a 9', 'Part 1']) {
      const name = `${prefix}${title}.S02.${range}.1080p.WEB-DL`
      const out = run({ about: '', intent: { title: '9-1-1', kind: 'tv', season: 2 }, first: '', releases: [
        tv(name, 40, { size: 8 * GB }), tv('9-1-1.S02.COMPLETE.1080p.WEB-DL', 50, { size: 16 * GB }),
      ] })
      expect(out.serve.map(r => r.title), name).toEqual(['9-1-1.S02.COMPLETE.1080p.WEB-DL'])
    }
  })

  it('the country counts in any brackets', () => {
    for (const country of ['US', '[US]', '(US)', '{US}', '- US -', 'us']) for (const ep of ['S02E03', '[S02E03]', '(S02E03)', '- S02E03', '1080p S02E03']) {
      const name = `The Office ${country} ${ep} WEB-DL`
      allAre(firsts({ title: 'The Office', year: 2001, season: 2, episode: 3 }, [tv(name, 40), tv('The.Office.UK.2001.S02E03.WEB-DL', 5)]), 'The.Office.UK.2001.S02E03.WEB-DL')
    }
  })

  it.each([
    ['Stranger Things Volume 2 S04 1080p', 'Stranger.Things.S04.1080p.WEB-DL'], ['Stranger.Things.S04.Vol1.1080p', 'Stranger.Things.S04.COMPLETE.1080p'],
  ])('a torrent one name calls a volume is never the season: %s', (part, other) => {
    allAre(firsts({ title: 'Stranger Things', season: 4 }, [
      tv(part, 40, { id: 'b', size: 8 * GB }), tv(other, 40, { id: 'b', size: 8 * GB }), tv('Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL', 50, { size: 16 * GB }),
    ]), 'Stranger.Things.S04.COMPLETE.1080p.NF.WEB-DL')
  })

  it.each([1, 2, 5])('the country of a remake counts in season %i', season => {
    const ep = `S0${season}E03`
    allAre(firsts({ title: 'The Office', year: 2001, season, episode: 3 }, [tv(`The.Office.US.${ep}.1080p`, 40), tv(`The.Office.UK.2001.${ep}.1080p`, 5)]), `The.Office.UK.2001.${ep}.1080p`)
  })

  it('the asked year counts whichever name of the torrent states it', () => {
    const list = firsts({ title: 'The Office', year: 2001, season: 2, episode: 3 }, [
      tv('The.Office.UK.2001.S02E03.1080p', 5, { id: 'a' }), tv('The.Office.S02E03.1080p', 4, { id: 'a' }), tv('The.Office.US.2005.S02E03.1080p', 40),
    ])
    expect(list).not.toContain('The.Office.US.2005.S02E03.1080p')
    expect(list).not.toContain(undefined)
  })
})

describe('sameTitle', () => {
  const office = { title: 'The Office', aliases: [], year: 2001, kind: 'tv' as const, season: 2, episode: 3, resolution: '' as const, audio: '' as const }
  const both = [2001, 2005].map(year => ({ title: 'The Office', year, kind: 'tv' as const }))
  const rankOf = (title: string) => {
    const out = rankSearchResults([{ title, infoHash: 'a'.repeat(40), seeders: 5 } as SearchResult], office, both)
    return [...out.serve, ...out.uncertain, ...out.other][0].rank
  }
  it.each([
    ['The.Office.2001.S02E03.1080p', true], ['The.Office.2001.S02.1080p', true],
    ['The.Office.2005.S02E03.1080p', false], ['The.Office.2005.S02.1080p', false], ['The.Office.2005.S01-S09.1080p', false],
  ])('%s: %s', (title, expected) => expect(sameTitle(rankOf(title))).toBe(expected))
})

// Names seen in real searches.
describe('real names', () => {
  const ask = (intent: Partial<RankIntent>) => ({ title: '', aliases: [], year: 0, kind: 'tv' as const, season: 0, episode: 0, resolution: '' as const, audio: '' as const, ...intent })
  const verdict = (title: string, intent: Partial<RankIntent>, extra: Partial<SearchResult> = {}) => {
    const out = rankSearchResults([{ title, infoHash: 'a'.repeat(40), seeders: 5, ...extra } as SearchResult], ask(intent))
    const [item] = [...out.serve, ...out.uncertain, ...out.other]
    return [item.rank.verdict, item.rank.reason]
  }
  it.each([
    ['Ruptura 2ª Temporada 03º EPISÓDIO Dual 5.1 1080P', 'serve', undefined],
    ['Ruptura 2ª Temporada 06º EPISÓDIO Dual 5.1 1080P', 'other', 'episode'],
    ['Ruptura 2ª Temporada 10º Episódio', 'other', 'episode'],
    ['Ruptura 2ª Temporada 3º Episódio 720p', 'serve', undefined],
    ['Ruptura 2ª Temporada 4º Episódio 1080p', 'other', 'episode'],
    ['Ruptura 2ª Temporada 01º e 02º Episódio', 'other', 'episode'],
    ['Ruptura Temporada 2 - 03º Episódio', 'serve', undefined],
    ['Ruptura Temporada 2 - 04º Episódio', 'other', 'episode'],
    ['Ruptura 2ª Temporada 03º Episódio 5.1 1080p', 'serve', undefined],
    ['Ruptura 2ª Temporada 1º ao 5º Episódio', 'uncertain', 'episodeUnmarked'],
  ])('%s', (title, expected, reason) => {
    expect(verdict(title, { title: 'Ruptura', season: 2, episode: 3 })).toEqual([expected, reason])
  })
  it('keeps adult releases away from the matches', () => {
    expect(verdict('Dark Side [1080p]', { title: 'Dark' }, { categoryId: 6000 })).toEqual(['other', 'adult'])
    expect(verdict('Dark S01 1080p', { title: 'Dark', season: 1 }, { categoryId: 6040 })).toEqual(['other', 'adult'])
  })
  it.each([[6040, 0], [0, 6040]])('believes the source that says adult: %d, %d', (...categories) => {
    const rows = categories.map((categoryId, i) => ({ title: 'Dark S01 1080p', infoHash: 'a'.repeat(40), seeders: 5, tracker: `t${i}`, categoryId } as SearchResult))
    expect(rankSearchResults(rows, ask({ title: 'Dark', season: 1 })).other.map(r => r.rank.reason)).toEqual(['adult'])
  })
  it('does not take a longer title for the requested one', () => {
    expect(verdict('La.Casa.de.Papel.S01.1080p', { title: 'Casa de Papel', season: 1 })[0]).toBe('serve')
    expect(verdict('In.The.Dark.S01.1080p', { title: 'Dark', season: 1 })).toEqual(['uncertain', 'titleWords'])
    expect(verdict('In.The.Dark.S01.1080p', { title: 'In the Dark', season: 1 })[0]).toBe('serve')
    expect(verdict('The.Office.S01.1080p', { title: 'Office', season: 1 })[0]).toBe('serve')
  })
})
