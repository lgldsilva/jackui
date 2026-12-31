import { createHash } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import type { AudioFlags, SearchResult } from '../api/client'
import type { ChatRankCandidate, RankIntent, RankVerdict } from './chatRank'
import { RANK_SECTION_LIMIT, rankSearchResults, resultIdentity } from './chatRank'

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
    // Without a catalog nothing tells the 2005 one apart: equal or later years are taken.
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

  it('never puts an "other" or an "uncertain" above a "serve"', () => {
    for (const ask of ASKS) {
      const out = run(ask)
      const order = [...out.serve, ...out.uncertain, ...out.other].map(r => r.rank.verdict)
      expect(order).toEqual([...order].sort((a, b) => ['serve', 'uncertain', 'other'].indexOf(a) - ['serve', 'uncertain', 'other'].indexOf(b)))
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
      // Current seeds beat resolution.
      [base, { name: 'Dune.2021.2160p.BluRay', verdict: 'serve', seeds: 0, size: 1 * GB }],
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
    const results = [toResult({ name: 'The.Office.2005.S01E01.1080p', verdict: 'serve' }), toResult({ name: 'The.Office.1080p', verdict: 'serve' })]
    expect(rankSearchResults(results, { ...INTENT, title: 'The Office', kind: 'tv' }, catalog).total).toEqual({ serve: 2, uncertain: 0, other: 0 })
    const movie = rankSearchResults(results, { ...INTENT, title: 'The Office', kind: 'movie', year: 2005 }, catalog)
    expect(movie.uncertain.map(r => r.rank.reason)).toEqual(['noYear'])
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
})
