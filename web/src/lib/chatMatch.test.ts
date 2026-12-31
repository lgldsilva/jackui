import { seasonEpisodeFit } from './chatEpisodes'
import { describe, expect, it } from 'vitest'
import {
  buildLibraryKeywords,
  extractYears,
  libraryFit,
  normalizeText,
  normalizeTokens,
  pickSearchWord,
  type LibraryFit,
} from './chatMatch'

describe('normalizeText / normalizeTokens', () => {
  it.each([
    ['Amélie', 'amelie', ['amelie']],
    ['Duna.Parte.Dois.2024.mkv', 'duna parte dois 2024 mkv', ['duna', 'parte', '2', '2024', 'mkv']],
    ['Dune.Part.Two.2024.mkv', 'dune part two 2024 mkv', ['dune', 'part', '2', '2024', 'mkv']],
    ['Rocky.III.mkv', 'rocky iii mkv', ['rocky', '3', 'mkv']],
    ['Rocky Three', 'rocky three', ['rocky', '3']],
    ['Capítulo 02 - Vinte', 'capitulo 02 vinte', ['capitulo', '2', '20']],
    ['   ', '', []],
  ])('normalizes %j', (input, expectedText, expectedTokens) => {
    expect(normalizeText(input)).toBe(expectedText)
    expect(normalizeTokens(input)).toEqual(expectedTokens)
  })
})

describe('pickSearchWord / buildLibraryKeywords', () => {
  it.each([
    ['Duna 2', ['duna']],
    ['O Senhor dos Anéis', ['senhor']],
    ['Os Anéis', ['anéis', 'aneis']],
    ['Amélie', ['amélie', 'amelie']],
    ['Parte Dois', ['parte']],
    ['', []],
  ])('builds keywords for %j', (title, expected) => {
    expect(buildLibraryKeywords(title)).toEqual(expected)
  })

  it('deduplicates keywords across title and aliases and skips markers/numbers', () => {
    expect(pickSearchWord('Dune Part Two')).toBe('dune')
    expect(buildLibraryKeywords('Duna 2', ['Dune Part Two', 'Duna Parte Dois', 'Dúna'])).toEqual([
      'duna',
      'dune',
      'dúna',
    ])
  })
})

describe('extractYears', () => {
  it.each([
    ['Duna.2021.2160p.WEB-DL.mkv', [], [2021]],
    ['Blade.Runner.1080p.mkv', [], []],
    ['Duna.1920x1080.mkv', [], []],
    ['Duna.2021.1920x1080.x264.mkv', [], [2021]],
    ['Duna_1920×1080_mkv', [], []],
    ['Duna.2048x858.mkv', [], []],
    ['Duna.2000kbps.mkv', [], []],
    ['Duna.2021.5GB.mkv', [], [2021]],
    ['Duna.2021.10bit.mkv', [], [2021]],
    ['Akira.1080p.[1984CAFE].mkv', [], []],
    ['Blade.Runner.2049.1080p.mkv', [2049], []],
    ['Blade.Runner.2049.2017.1080p.mkv', [2049], [2017]],
    ['1984.1984.1080p.mkv', [1984], [1984]],
  ])('%s (ignored=%j) -> %j', (name, ignored, expected) => {
    expect(extractYears(name, ignored)).toEqual(expected)
  })
})

const fitOf = (want: boolean | LibraryFit): LibraryFit => {
  if (typeof want === 'string') return want
  return want ? 'yes' : 'no'
}

const MATCH_CASES = [
  // Dimensions & year-like numbers inside the title
  ['Duna (2021) accepts 1920x1080', 'Duna.1920x1080.mkv', { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 }, true],
  ['Duna (2021) accepts 2021.10bit.5GB', 'Duna.2021.1920x1080.10bit.5GB.mkv', { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 }, true],
  ['Duna (2021) accepts yearless file', 'Duna.mkv', { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 }, true],
  ['Duna (2021) rejects 1984', 'Duna.1984.1080p.mkv', { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 }, false],
  ['Duna (2021) ignores 2000kbps', 'Duna.1080p.2000kbps.mkv', { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 }, true],
  ['Blade Runner 2049 (2017) accepts yearless', 'Blade.Runner.2049.1080p.mkv', { title: 'Blade Runner 2049', aliases: [], year: 2017, season: 0, episode: 0 }, true],
  ['Blade Runner 2049 (2017) accepts 2017', 'Blade.Runner.2049.2017.1080p.mkv', { title: 'Blade Runner 2049', aliases: [], year: 2017, season: 0, episode: 0 }, true],
  ['Blade Runner 2049 (2017) rejects 2020', 'Blade.Runner.2049.2020.1080p.mkv', { title: 'Blade Runner 2049', aliases: [], year: 2017, season: 0, episode: 0 }, false],
  ['Blade Runner (1982) rejects 2049', 'Blade.Runner.2049.1080p.mkv', { title: 'Blade Runner', aliases: [], year: 1982, season: 0, episode: 0 }, false],
  ['Blade Runner accepts 1982', 'Blade.Runner.1982.1080p.mkv', { title: 'Blade Runner', aliases: [], year: 0, season: 0, episode: 0 }, true],
  ['1917 (2019) accepts 1917.mkv', '1917.mkv', { title: '1917', aliases: [], year: 2019, season: 0, episode: 0 }, true],
  ['1917 (2019) accepts 2019 UHD', '1917.2019.2160p.UHD.TrueHD.7.1.Atmos.mkv', { title: '1917', aliases: [], year: 2019, season: 0, episode: 0 }, true],
  ['1917 (2019) rejects 2015', '1917.2015.1080p.mkv', { title: '1917', aliases: [], year: 2019, season: 0, episode: 0 }, false],
  ['1984 (1984) accepts 1984.1984', '1984.1984.1080p.mkv', { title: '1984', aliases: [], year: 1984, season: 0, episode: 0 }, true],
  ['1984 (1984) rejects 1956', '1984.1956.mkv', { title: '1984', aliases: [], year: 1984, season: 0, episode: 0 }, false],
  ['2001 (1968) accepts alias', '2001.A.Space.Odyssey.1968.1080p.AAC.2.0.mkv', { title: '2001: Uma Odisseia no Espaço', aliases: ['2001: A Space Odyssey'], year: 1968, season: 0, episode: 0 }, true],
  ['2012 (2009) accepts 2009', '2012.2009.1080p.mkv', { title: '2012', aliases: [], year: 2009, season: 0, episode: 0 }, true],
  ['2012 (2009) rejects 2015', '2012.2015.1080p.mkv', { title: '2012', aliases: [], year: 2009, season: 0, episode: 0 }, false],
  ['Akira (1988) ignores CRC32 hex tag', '[SubsPlease]_Akira_(1080p)_[1984CAFE].mkv', { title: 'Akira', aliases: [], year: 1988, season: 0, episode: 0 }, true],
  // Tech metadata vs title numbers (preserving II / Dois / Two / IV)
  ['Duna 2 rejects AAC.2.0', 'Duna.1080p.AAC.2.0.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects AAC2.0 + x265 + 10bit', 'Duna.2021.1080p.BluRay.x265.10bit.AAC2.0.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects AAC_2_0', 'Duna_2021_1080p_AAC_2_0.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects 2.5GB', 'Duna.2021.2.5GB.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects 2,5.GB', 'Duna.2021.2,5.GB.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects 2CH', 'Duna.2021.1080p.2CH.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects 2.1 audio', 'Duna.2021.1080p.2.1.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects MPEG-2', 'Duna.2021.MPEG-2.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects S02E01', 'Duna.S02E01.1080p.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects 2x01', 'Duna.2x01.1080p.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 rejects Duna.2021.mkv', 'Duna.2021.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, false],
  ['Duna 2 accepts Parte.II with AAC.2.0', 'Duna.Parte.II.2024.1080p.AAC.2.0.H.264.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, true],
  ['Duna 2 accepts Parte.Dois', 'Duna.Parte.Dois.2024.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, true],
  ['Duna 2 accepts Part.Two alias', 'Dune.Part.Two.2024.mkv', { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 }, true],
  ['Duna 2 accepts Duna.2 with DDP5.1', 'Duna.2.2024.2160p.DDP5.1.10bit.mkv', { title: 'Duna 2', aliases: [], year: 0, season: 0, episode: 0 }, true],
  ['Duna 2 accepts bracketed release', '[TRiP] Duna - 2 (2024) [1080p] [AAC 2.0].mkv', { title: 'Duna 2', aliases: [], year: 2024, season: 0, episode: 0 }, true],
  ['Duna 5 rejects DDP.5.1', 'Duna.2021.DDP.5.1.Atmos.mkv', { title: 'Duna 5', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 7 rejects TrueHD.7.1.4', 'Duna.2021.TrueHD.7.1.4.mkv', { title: 'Duna 7', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 10 rejects 10bit H.265', 'Duna.2021.10bit.H.265.mkv', { title: 'Duna 10', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Duna 10 rejects 10-bit HDR10+', 'Duna.2021.10-bit.HDR10+.mkv', { title: 'Duna 10', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Alien 3 rejects E-AC-3', 'Alien.1979.1080p.E-AC-3.5.1.mkv', { title: 'Alien 3', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Jason X rejects DTS-X', 'Jason.1990.1080p.DTS-X.mkv', { title: 'Jason X', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Rocky Three accepts III', 'Rocky.III.1982.1080p.AAC.2.0.mkv', { title: 'Rocky Three', aliases: [], year: 0, season: 0, episode: 0 }, true],
  ['Rocky Three rejects II', 'Rocky.II.1979.1080p.E-AC-3.5.1.mkv', { title: 'Rocky Three', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['O Poderoso Chefão 2 accepts II', 'O.Poderoso.Chefao.II.1974.1080p.x264.AC3.5.1.mkv', { title: 'O Poderoso Chefão 2', aliases: [], year: 0, season: 0, episode: 0 }, true],
  ['O Poderoso Chefão 2 rejects first', 'O.Poderoso.Chefao.1972.1080p.x264.AAC.2.0.mkv', { title: 'O Poderoso Chefão 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Star Wars Episode 4 accepts IV', 'Star.Wars.Episode.IV.1977.1080p.mkv', { title: 'Star Wars Episode 4', aliases: [], year: 1977, season: 0, episode: 0 }, true],
  ['Star Wars Episode 4 rejects V', 'Star.Wars.Episode.V.1980.1080p.mkv', { title: 'Star Wars Episode 4', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['John Wick 4 accepts Chapter 4', 'John.Wick.Chapter.4.2023.2160p.DDP5.1.H.265.mkv', { title: 'John Wick 4', aliases: [], year: 2023, season: 0, episode: 0 }, true],
  ['John Wick 4 rejects 4.2GB', 'John.Wick.2014.1080p.4.2GB.mkv', { title: 'John Wick 4', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Kill Bill 2 accepts Vol.2', 'Kill.Bill.Vol.2.2004.1080p.AAC.2.0.mkv', { title: 'Kill Bill 2', aliases: [], year: 0, season: 0, episode: 0 }, true],
  ['Kill Bill 2 rejects Vol.1', 'Kill.Bill.Vol.1.2003.1080p.AAC.2.0.mkv', { title: 'Kill Bill 2', aliases: [], year: 0, season: 0, episode: 0 }, false],
  ['Amélie matches without accents', 'Amelie.2001.mkv', { title: 'Amélie', aliases: [], year: 0, season: 0, episode: 0 }, true],
  // Separators, brackets & multi-episode
  ['S02 accepts S02E03', 'Ruptura.S02E03.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 }, true],
  ['S02E03 accepts underscores', 'Ruptura_S02E03_1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 }, true],
  ['S02E03 accepts hyphen + brackets', '[Sub]_Ruptura-S02E03_[1080p].mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 }, true],
  ['S02E03 accepts 2x03 underscores', 'Ruptura_2x03_720p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 }, true],
  ['S02E03 accepts S02.E03', 'Ruptura.S02.E03.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 }, true],
  ['S02E04 accepts S02E03E04', 'Ruptura.S02E03E04.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 4 }, true],
  ['S02E04 accepts S02E03.E04', 'Ruptura.S02E03.E04.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 4 }, true],
  ['S02E04 accepts S02E03-E05', 'Ruptura.S02E03-E05.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 4 }, true],
  ['S02E04 accepts S02E03-04 underscore', 'Ruptura_S02E03-04_1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 4 }, true],
  ['S02E06 rejects S02E03-E05', 'Ruptura.S02E03-E05.1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 6 }, false],
  ['S02E10 rejects S02E03-10bit', 'Ruptura.S02E03-10bit.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 10 }, false],
  ['S02E03 rejects S02E04', 'Ruptura.S02E04.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 }, false],
  ['S01E03 rejects S02E03', 'Ruptura.S02E03.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 1, episode: 3 }, false],
  ['S02 accepts Temporada_2 underscore', 'Ruptura_Temporada_2_Completa.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 }, true],
  ['S02 accepts Season-2 hyphen', 'Ruptura-Season-2-1080p.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 }, true],
  ['S02 accepts Temporada 2', 'Ruptura Temporada 2 Completa.mkv', { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 }, true],
  ['Anime S03E12 underscores + brackets', '[Erai-raws]_Shingeki_no_Kyojin_-_S03E12_[1080p].mkv', { title: 'Shingeki no Kyojin', aliases: [], year: 0, season: 3, episode: 12 }, true],
  ['Game of Thrones (2011) S01E01 ignores 1920x1080', 'Game.of.Thrones.S01E01.1920x1080.x265.10bit.DDP5.1.mkv', { title: 'Game of Thrones', aliases: [], year: 2011, season: 1, episode: 1 }, true],
  ['Empty title rejects', 'Duna.mkv', { title: '', aliases: [], year: 0, season: 0, episode: 0 }, false],
] as const

describe('libraryFit', () => {
  it.each(MATCH_CASES)('%s', (_label, name, intent, want) => {
    expect(libraryFit(name, intent)).toBe(fitOf(want))
  })
})

describe('season packs', () => {
  it.each([
    ['Friends.S01-S10.1080p', 5, true],
    ['Friends.S01-S10.1080p', 11, false],
    ['Friends Season 1-5', 3, true],
    ['Friends Temporadas 1 a 5', 5, true],
    ['Friends 2ª Temporada', 2, true],
    ['Friends 2nd Season 1080p', 2, true],
    ['Friends 2ª Temporada', 3, false],
    ['Friends.S02E03-04.mkv', 4, false],
    ['Friends.S01.10bit.mkv', 5, false],
  ])('%s, season %i: %s', (name, season, expected) => {
    expect(libraryFit(name, { title: 'Friends', aliases: [], year: 0, season, episode: 0 })).toBe(fitOf(expected))
  })
})

describe('numeric titles and channel layouts', () => {
  it.each([
    ['2012', 2009, '2012.mkv', true],
    ['2012', 2009, '[Group] 2012 (2009) [1080p].mkv', true],
    ['2012', 0, '2012.2009.1080p.mkv', true],
    ['2012', 2009, 'Skyfall (2012).mkv', false],
    ['2012', 2009, 'The.Avengers.2012.1080p.BluRay.mkv', false],
    ['2012', 0, 'Django.Unchained.2012.720p.mkv', false],
    ['2012', 0, '(2012) Skyfall.mkv', false],
    ['1917', 2019, 'Filme 1917 (2019).mkv', true],
    ['Duna 2', 0, 'Duna.2021.1080p.BluRay.2.0CH.x264.mkv', false],
    ['Duna 2', 0, 'Duna.2021.1080p.DTS-HD.MA.2.0CH.mkv', false],
    ['Duna 2', 0, 'Duna.2021.1080p.E-AC-3.2.0CH.mkv', false],
    ['Duna 2', 0, 'Duna_2021_1080p_2_0CH.mkv', false],
    ['Duna 5', 0, 'Duna.2021.1080p.5.1CH.mkv', false],
    ['Duna 7', 0, 'Duna.2021.7.1.4CH.mkv', false],
    ['Toy Story 4', 0, 'Toy.Story.4.2.0CH.mkv', true],
  ])('%s (%i) in %s: %s', (title, year, name, expected) => {
    expect(libraryFit(name, { title, aliases: [], year, season: 0, episode: 0 })).toBe(fitOf(expected))
  })

  it.each(['Ruptura.Season2.1080p', 'Ruptura.Temporada2.1080p'])('season glued to its word: %s', (name) => {
    expect(libraryFit(name, { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 })).toBe('yes')
  })
})

describe('one-word titles', () => {
  it.each<[string, string[], number, string, boolean | LibraryFit]>([
    ['Up', ['Altas Aventuras'], 2009, 'Up.in.the.Air.2009.1080p.mkv', 'maybe'],
    ['It', ['It: A Coisa'], 2017, 'It.Comes.at.Night.2017.1080p.BluRay.x264.mkv', 'maybe'],
    ['The Matrix', [], 0, 'The.Matrix.Reloaded.2003.mkv', 'maybe'],
    ['Up', ['Altas Aventuras'], 2009, 'Up.2009.1080p.mkv', true],
    ['Up', ['Up: Altas Aventuras'], 2009, 'Up.Altas.Aventuras.2009.DUAL.mkv', true],
    ['It', ['It: A Coisa'], 2017, 'It.2017.1080p.BluRay.x264-GRUPO.mkv', true],
    ['It', [], 2017, 'It.Chapter.One.2017.mkv', true],
    ['The Matrix', [], 1999, 'Matrix (1999) Dublado.mkv', true],
    ['Duna', ['Dune'], 2021, 'Duna - Dune (2021).mkv', true],
    ['Duna', ['Dune'], 2021, 'WWW.SITE.COM - Duna.2021.mkv', true],
    ['Duna', ['Dune'], 2021, '[Grupo] Duna Parte Um (2021) [1080p].mkv', true],
    ['Duna', [], 0, 'Duna Filme Completo Dublado.mkv', true],
    ['Duna', [], 0, 'Duna.DUAL.WEB-DL.1080p.mkv', true],
    ['Naruto', [], 0, '[Grupo] Naruto - 05 [720p].mkv', true],
    ['Alien 3', [], 0, 'Alien.1979.1080p.AC-3.5.1CH.mkv', false],
    ['Duna 2', [], 0, 'Duna.2021.1080p.BluRay.2.0 CH.x264.mkv', false],
  ])('%s %j (%i) in %s: %s', (title, aliases, year, name, expected) => {
    expect(libraryFit(name, { title, aliases, year, season: 0, episode: 0 })).toBe(fitOf(expected))
  })

  it.each(['Ruptura.S02E03.Quem.Vive.1080p.mkv', 'Ruptura 2ª Temporada E03 S02E03.mkv', 'Ruptura.Severance.S02E03.mkv'])('series: %s', (name) => {
    expect(libraryFit(name, { title: 'Ruptura', aliases: ['Severance'], year: 2022, season: 2, episode: 3 })).toBe('yes')
  })
})

describe('uncertain names and extra files', () => {
  it.each([
    ['Up', 2009, 'Up - Altas Aventuras (2009).mkv', 'maybe'],
    ['Alien', 1979, 'Alien - O Oitavo Passageiro (1979).mkv', 'maybe'],
    ['It', 2017, 'It.A.Coisa.2017.1080p.mkv', 'maybe'],
    ['Up', 2009, 'Up.in.the.Air.2009.1080p.mkv', 'maybe'],
    ['Up', 2009, 'Up.in.the.Air.2010.1080p.mkv', 'no'],
    ['The Office', 2005, 'The.Office.US.2005.S01E01.1080p.mkv', 'yes'],
    ['The 100', 2014, 'The.100.2014.S01E01.1080p.mkv', 'yes'],
    ['Duna', 2021, 'Duna.2021.1080p.mkv', 'yes'],
    ['Duna', 2021, 'Duna.2021.1080p.pt-BR.srt', 'no'],
    ['Duna', 2021, 'Duna.2021.1080p.nfo', 'no'],
    ['Duna', 2021, 'Duna.2021.1080p', 'yes'],
  ])('%s (%i) in %s: %s', (title, year, name, fit) => {
    expect(libraryFit(name, { title, aliases: [], year, season: 0, episode: 0 })).toBe(fit)
  })
})

describe('episodes without a season', () => {
  it.each([
    ['Chernobyl.2019.S01E01.1080p.mkv', 'no'],
    ['Chernobyl.2019.S01E03.1080p.mkv', 'yes'],
    ['Chernobyl.2019.S01E02-E04.1080p.mkv', 'yes'],
    ['Chernobyl.2019.S01.1080p', 'maybe'],
  ])('episode 3 in %s: %s', (name, fit) => {
    expect(libraryFit(name, { title: 'Chernobyl', aliases: [], year: 2019, season: 0, episode: 3 })).toBe(fit)
  })

  it.each([
    ['Chernobyl.2019.S01-E03.1080p.mkv', 3, 'yes'],
    ['Chernobyl.2019.S01-E03.1080p.mkv', 4, 'no'],
    ['Chernobyl.2019.S01E03-E05.1080p.mkv', 4, 'yes'],
  ])('%s, S01E0%i: %s', (name, episode, fit) => {
    expect(libraryFit(name, { title: 'Chernobyl', aliases: [], year: 2019, season: 1, episode })).toBe(fit)
  })
})

describe('trailers, samples and lone audio', () => {
  it.each([
    ['Duna', 2021, 'Duna (2021)-trailer.mp4', 'no'],
    ['Duna', 2021, 'Duna.2021.1080p.sample.mkv', 'no'],
    ['Duna', 2021, 'Duna_2021_Sample.mkv', 'no'],
    ['Duna', 2021, 'Duna.2021.mp3', 'maybe'],
    ['Duna', 2021, 'Duna.2021.mka', 'maybe'],
    ['Duna', 2021, 'Duna (2021)-poster.webp', 'no'],
    ["Schindler's List", 1993, 'Schindlers.List.1993.1080p.mkv', 'yes'],
    ["Schindler's List", 1993, "Schindler's.List.1993.1080p.mkv", 'yes'],
    ['Schindler’s List', 1993, 'Schindler.s.List.1993.1080p.mkv', 'yes'],
    ["Grey's Anatomy", 2005, 'Greys.Anatomy.2005.S01E01.mkv', 'yes'],
    ["Don't Look Up", 2021, 'Dont.Look.Up.2021.1080p.mkv', 'yes'],
    ["L'Avventura", 1960, 'L.Avventura.1960.mkv', 'yes'],
    ['L.A. Confidential', 1997, 'LA.Confidential.1997.mkv', 'yes'],
    ["Schindler's List", 1993, 'The.List.1993.mkv', 'no'],
    ['Duna', 2021, 'Duna.2021.pt-BR.ac3', 'maybe'],
    ['Duna', 2021, 'Duna.2021.Making.Of.mkv', 'maybe'],
    ['Duna', 2021, 'Duna.2021.Extras.1080p.mkv', 'maybe'],
    ['Trailer Park Boys', 2001, 'Trailer.Park.Boys.2001.S01E01.mkv', 'yes'],
    ['The Interview', 2014, 'The.Interview.2014.1080p.mkv', 'yes'],
    ['Extras', 2005, 'Extras.2005.S01E01.mkv', 'yes'],
    ['9-1-1', 2018, '9.1.1.2018.S01E01.1080p.mkv', 'yes'],
    ['9-1-1', 2018, '9-1-1.2018.S01E01.DDP5.1.mkv', 'yes'],
  ])('%s (%i) in %s: %s', (title, year, name, fit) => {
    expect(libraryFit(name, { title, aliases: [], year, season: 0, episode: 0 })).toBe(fit)
  })
})

describe('an episode against packs and other seasons', () => {
  it.each([
    ['Chernobyl.2019.S01.1080p', 1, 3, 'maybe'],
    ['Chernobyl.2019.S01-S10.1080p', 5, 3, 'maybe'],
    ['Chernobyl.2019.S02.1080p', 1, 3, 'no'],
    ['Chernobyl.2019.S01E01.mkv', 1, 3, 'no'],
    ['Chernobyl.2019.S05E03.mkv', 0, 3, 'yes'],
    ['Chernobyl.2019.1080p', 1, 0, 'maybe'],
    ['Chernobyl.2019.1080p', 1, 3, 'maybe'],
    ['Chernobyl - 03 [720p].mkv', 0, 3, 'maybe'],
    ['Chernobyl - 03 [720p].mkv', 1, 3, 'maybe'],
    ['Chernobyl - 05 [720p].mkv', 0, 3, 'no'],
    ['Chernobyl Episódio 3.mkv', 0, 3, 'yes'],
    ['Chernobyl.EP05.mkv', 1, 3, 'no'],
  ])('%s, season %i episode %i: %s', (name, season, episode, fit) => {
    expect(libraryFit(name, { title: 'Chernobyl', aliases: [], year: 2019, season, episode })).toBe(fit)
  })
})

describe('episodes named without SxxEyy', () => {
  it.each([
    ['Friends (1994) - 2ª Temporada - Episódio 03.mkv', 0, 2, 'no'],
    ['Friends (1994) - 2ª Temporada - Episódio 03.mkv', 0, 3, 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03.mkv', 2, 3, 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03.mkv', 1, 3, 'no'],
    ['Friends (1994) - 2ª Temporada Completa', 0, 2, 'maybe'],
    ['Friends (1994) - 2ª Temporada Completa', 2, 3, 'maybe'],
    ...['-', '–', '—'].flatMap(dash => [
      [`Friends S02 Completa ${dash} 10 de 10 episódios 1080p`, 2, 3, 'maybe'],
      [`Friends S02 Completa ${dash} 10/10 1080p`, 2, 3, 'maybe'],
      [`Friends S02 Completa ${dash} 10 Arquivos 1080p`, 2, 3, 'maybe'],
      [`Friends S01${dash}S10 Complete 1080p`, 2, 3, 'maybe'],
      [`Friends S02 ${dash} 05 [1080p].mkv`, 2, 3, 'no'],
      [`Friends S02 ${dash} 05/12 [1080p].mkv`, 2, 3, 'no'],
      [`Friends S02 ${dash} 05 de 12 [1080p].mkv`, 2, 3, 'no'],
      [`Friends S02 ${dash} Episódio 10 de 10 [1080p].mkv`, 2, 3, 'no'],
      [`Friends S02 ${dash} Episódio 10 de 10 [1080p].mkv`, 2, 10, 'yes'],
      [`Friends S02 ${dash} Ep. 10/10 [1080p].mkv`, 2, 10, 'yes'],
      [`Friends S02 Completa ${dash} 01 a 10 [1080p]`, 2, 3, 'maybe'],
      [`Friends S02 Completa ${dash} 01 a 10 [1080p]`, 2, 11, 'no'],
      [`Friends S02 Completa ${dash} E01 a E10 [1080p]`, 2, 3, 'maybe'],
      [`Friends S02 Completa ${dash} Eps 1 ao 10 [1080p]`, 2, 3, 'maybe'],
      ...[3, 10].map(n => [`Friends S02 ${dash} 1 a 10 episódios [1080p]`, 2, n, 'maybe'] as [string, number, number, string]),
      [`Friends S02 ${dash} 1 a 10 episódios [1080p]`, 2, 11, 'no'],
      [`Friends S02 ${dash} 01-10 episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends S02 ${dash} 01-10 episódios [1080p]`, 2, 11, 'no'],
      [`Friends S02 ${dash} 6 a 10 episódios [1080p]`, 2, 3, 'no'],
      [`Friends S02 ${dash} 01 ${dash} 10 episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends S02 ${dash} 01 ${dash} 10 episódios [1080p]`, 2, 11, 'no'],
      [`Friends S02 ${dash} 1 ${dash} 10 episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends S02 ${dash} 1 ${dash} 10 episódios [1080p]`, 2, 11, 'no'],
      [`Friends S02 ${dash} 11 ${dash} 20 episódios [1080p]`, 2, 15, 'maybe'],
      [`Friends S02 ${dash} 11 ${dash} 20 episódios [1080p]`, 2, 3, 'no'],
      [`Friends Temporadas 1 e 2 ${dash} 24 Episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends 2ª Temporada ${dash} 24 Episódios [1080p]`, 2, 3, 'maybe'],
      ...[
        'Temporadas 1 a 10', 'Temporadas 1-10', 'Temporadas 1 - 10', 'Temporadas 1 – 10', 'Seasons 1 - 10', 'Temporadas 01 a 10', 'Temporadas 1 ao 10', 'Temporadas 1 até 10', 'Temporada 1 a 10', 'Temporada 1-10',
        'Seasons 1-10', 'Seasons 1 to 10', 'Season 1-10', 'S01-10', 'S01-S10', 'S01 a S10', 'S01 a 10', '1ª a 10ª Temporada', '10 Temporadas',
      ].flatMap(seasons => ['236 Episódios', '236 eps', '(236 Episódios)', 'Completa'].map(count => [`Friends ${seasons} ${dash} ${count} [1080p]`, 2, 3, 'maybe'] as [string, number, number, string])),
      ...['Temporadas 1 a 3', 'Temporadas 1-3', 'Temporadas 1, 2 e 3', 'S01-03', 'S01-S03'].map(seasons => [`Friends ${seasons} ${dash} 72 Episódios [1080p]`, 7, 3, 'no'] as [string, number, number, string]),
      ...['S02', 'Temporada 2', 'Temporada 02', '2ª Temporada'].flatMap(season => [
        [`Friends ${season} ${dash} 1 ${dash} 10 episódios [1080p]`, 2, 3, 'maybe'] as [string, number, number, string], [`Friends ${season} ${dash} 1 a 10 episódios [1080p]`, 2, 11, 'no'] as [string, number, number, string],
      ]),
      [`Friends Temporada 2 ${dash} 24 Episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends Temporada 02 ${dash} 24 Episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends Temporadas 01 e 02 ${dash} 24 Episódios [1080p]`, 2, 3, 'maybe'],
      [`Friends Temporadas 01 e 02 ${dash} 24 Episódios [1080p]`, 3, 3, 'no'],
      [`Friends S02 ${dash} E01 ao E10 [1080p]`, 2, 3, 'yes'],
      [`Friends S02 ${dash} E01 ao E10 [1080p]`, 2, 11, 'no'],
      [`Friends S02 ${dash} 2 CDs [1080p]`, 2, 3, 'maybe'],
    ] satisfies [string, number, number, string][]),
    ['Friends (1994) - Temporada 2 - 03.mkv', 2, 3, 'maybe'],
    ['Friends (1994) - Season 2 [1080p]', 0, 2, 'maybe'],
    ['Friends (1994) - 01-12 [1080p]', 0, 3, 'maybe'],
    ['Friends (1994) - 01-12 [1080p]', 0, 13, 'no'],
    ['Friends (1994) - 5.1CH - 1080p', 0, 5, 'maybe'],
    ['Friends.1994.T02E03.mkv', 2, 3, 'yes'],
    ['Friends.1994.T02E03.mkv', 2, 4, 'no'],
  ])('%s, season %i episode %i: %s', (name, season, episode, fit) => {
    expect(libraryFit(name, { title: 'Friends', aliases: [], year: 1994, season, episode })).toBe(fit)
  })

  it.each([
    ["We're the Millers", 2013, 'We.re.the.Millers.2013.1080p.mkv'],
    ["We're the Millers", 2013, 'Were.the.Millers.2013.1080p.mkv'],
    ["You've Got Mail", 1998, 'You.ve.Got.Mail.1998.1080p.mkv'],
  ])('%s (%i) in %s', (title, year, name) => {
    expect(libraryFit(name, { title, aliases: [], year, season: 0, episode: 0 })).toBe('yes')
  })
})

// What a name holds, against every season and episode asked for. The last
// column is the answer for an episode it holds; any other must be 'no'.
describe('names against every season and episode', () => {
  const all = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]
  const holds = (list: number[], n: number) => n === 0 || list.includes(n)
  it.each<[string, number[], number[], LibraryFit]>([
    ['Friends.1994.S02E03.mkv', [2], [3], 'yes'],
    ['Friends.1994.2x03.mkv', [2], [3], 'yes'],
    ['Friends.1994.S02E03-05.mkv', [2], [3, 4, 5], 'yes'],
    ['Friends (1994) - S02E03 - E04.mkv', [2], [3, 4], 'yes'],
    ['Friends (1994) S02 E03.mkv', [2], [3], 'yes'],
    ['Friends (1994) - S02E03 e E04.mkv', [2], [3, 4], 'yes'],
    ['Friends (1994) - Temporada 2 - 24 Episódios - 4 DVDs', [2], all, 'maybe'],
    ['Friends (1994) - Temporada 2 - 24 Episódios 2 Áudios', [2], all, 'maybe'],
    ['Friends (1994) - Season 2 - 24 Episodes 2 Idiomas', [2], all, 'maybe'],
    ['Friends (1994) - S02E03 + E04.mkv', [2], [3, 4], 'yes'],
    ['Friends (1994) S02 E 03.mkv', [2], [3], 'yes'],
    ['Friends.1994.S02E03-10-bit.mkv', [2], [3], 'yes'],
    ['Friends.1994.S02E03-10bit.mkv', [2], [3], 'yes'],
    ['Friends.1994.S02E03.5.1.mkv', [2], [3], 'yes'],
    ['Friends (1994) - S02E03 - 5.1 Dublado.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03 - 5.1 Dublado.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03 - 7.1.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03 - 2.0.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódio 03 - 1080p.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada Ep 03.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - 2ª Temporada - 03 - 5.1.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - 2ª Temp. - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - 2a Temporada - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) 2nd Season - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - Temporada 2 - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - S02 - 03.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - 03 - 2ª Temporada.mkv', [2], [3], 'maybe'],
    ['Friends (1994) - 2ª Temporada - 01-05', [2], [1, 2, 3, 4, 5], 'maybe'],
    ['Friends.1994.S02.1080p', [2], all, 'maybe'],
    ['Friends.1994.S02.5.1.1080p', [2], all, 'maybe'],
    ['Friends.1994.S01-10bit', [1], all, 'maybe'],
    ['Friends (1994) - 2ª Temporada Completa', [2], all, 'maybe'],
    ['Friends (1994) - 2ª Temporada - 5.1 Dublado', [2], all, 'maybe'],
    ['Friends.1994.Temporada.2.5.1.Dublado', [2], all, 'maybe'],
    ['Friends.1994.S01-10.Complete.1080p', all, all, 'maybe'],
    ['Friends.1994.S01-S10.1080p', all, all, 'maybe'],
    ['Friends (1994) - Temporadas 1 a 5', [1, 2, 3, 4, 5], all, 'maybe'],
    ['Friends (1994) - Temporadas 1 e 3', [1, 3], all, 'maybe'],
    ['Friends (1994) - 1ª a 5ª Temporada', [1, 2, 3, 4, 5], all, 'maybe'],
    ['Friends (1994) - 1ª e 2ª Temporada', [1, 2], all, 'maybe'],
    ['Friends (1994) - 1ª e 3ª Temporadas', [1, 3], all, 'maybe'],
    ['Friends (1994) - 1ª, 2ª e 5ª Temporadas', [1, 2, 5], all, 'maybe'],
    ['Friends (1994) - S01 e S03', [1, 3], all, 'maybe'],
    ['Friends (1994) - 10 Temporadas', all, all, 'maybe'],
    ['Friends (1994) - Temporada 2 E 03.mkv', [2], [3], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódios 03 e 04.mkv', [2], [3, 4], 'yes'],
    ['Friends (1994) - 2ª Temporada - Episódios 03, 05 e 07.mkv', [2], [3, 5, 7], 'yes'],
    ['Friends (1994) - S01 a S05', [1, 2, 3, 4, 5], all, 'maybe'],
    ['Friends (1994) - Temporada 1-3 Completa', [1, 2, 3], all, 'maybe'],
    ...['S01 e S03', 'S01 e 03', 'S01, S03', 'S01+S03', 'Temporada 1 e 3', 'Temporada 1 & 3', 'Temporada 01 e 03',
      'Temporadas 1 e 3', 'Temporadas 1, 3', 'Season 1 and 3', 'Seasons 1 & 3', '1 e 3 Temporada',
      '1ª e 3ª Temporadas', '1ª, 3ª Temporadas', '1ª & 3ª Temporada', '1ª Temporada e 3ª Temporada',
    ].flatMap(list => [list, `${list} Completas`, `${list} - 5.1 Dublado`, `${list} 1080p`])
      .map((list): [string, number[], number[], LibraryFit] => [`Friends (1994) - ${list}`, [1, 3], all, 'maybe']),
    ...['TEMPORADA 1 E 3 COMPLETAS', 'TEMPORADAS 01 E 03', '1ª E 3ª TEMPORADAS', 'S01 E S03']
      .map((list): [string, number[], number[], LibraryFit] => [`FRIENDS (1994) - ${list}`, [1, 3], all, 'maybe']),
  ])('%s', (name, seasons, episodes, held) => {
    const wrong: string[] = []
    for (const season of [0, ...all]) {
      for (const episode of [0, ...all]) {
        const fit = libraryFit(name, { title: 'Friends', aliases: [], year: 1994, season, episode })
        const holding = holds(seasons, season) && holds(episodes, episode)
        // Whether a listed season is sure is checked below.
        const good = episode === 0 ? holding === (fit !== 'no') : fit === (holding ? held : 'no')
        if (!good) wrong.push(`S${season}E${episode}: ${fit}`)
      }
    }
    expect(wrong).toEqual([])
  })

  // Seasons asked for without an episode: only a number marked as a season is sure.
  it.each<[string, number[], number[]]>([
    ['Temporada 8, 6 episódios', [8], []],
    ['Season 8, 6 Episodes', [8], []],
    ['Temporada 8 - 6 eps', [8], []],
    ['S01 + 2 Especiais', [1], []],
    ['S01 + 2 OVAs', [1], []],
    ['S01, 2 Filmes', [1], []],
    ['S01 + 2 Curtas', [1], [2]],
    ['Temporada 2 E 10 - Aquele com o Russ.mkv', [2], [10]],
    ['Temporadas 1, 3 e 5', [1], [3, 5]],
    ['Temporada 1 e 3 Completas', [1], [3]],
    ['1, 3 e 5 Temporadas', [5], [1, 3]],
    ['1ª, 3ª e 5ª Temporadas', [1, 3, 5], []],
    ['S01, S03 e S05', [1, 3, 5], []],
    ['S01-S03', [1, 2, 3], []],
    ['Temporadas 1 a 3', [1, 2, 3], []],
    ['1ª a 3ª Temporada', [1, 2, 3], []],
    ['S01-03', [1], [2, 3]],
    ['S01 e 03', [1], [3]],
    ['5 Temporadas', [1, 2, 3, 4, 5], []],
  ])('%s: which seasons are sure', (tail, sure, likely) => {
    const got = { sure: [] as number[], likely: [] as number[] }
    for (let season = 1; season <= 12; season++) {
      const fit = libraryFit(`Friends (1994) - ${tail}`, { title: 'Friends', aliases: [], year: 1994, season, episode: 0 })
      if (fit === 'yes') got.sure.push(season)
      if (fit === 'maybe') got.likely.push(season)
    }
    expect(got).toEqual({ sure, likely })
  })

  it('only offers what is inside a range of named episodes', () => {
    const fit = (name: string, episode: number) =>
      libraryFit(name, { title: 'Friends', aliases: [], year: 1994, season: 0, episode })
    expect([1, 5, 12, 13].map(n => fit('Friends (1994) - Episódios 01 - 12', n))).toEqual(['yes', 'maybe', 'maybe', 'no'])
    expect([3, 4].map(n => fit('Friends (1994) - Episódio 03 - 12 Homens.mkv', n))).toEqual(['yes', 'maybe'])
  })
})

// Every way of writing the season with every way of writing the episodes: two
// readings that work alone must not get in each other's way.
describe('seasons and episodes written together', () => {
  const seasons: Array<[string, number[], number[]]> = [
    ['Temporada 2', [2], []], ['Season 2', [2], []], ['2ª Temporada', [2], []], ['2nd Season', [2], []],
    ['S02', [2], []], ['Temporada 02', [2], []], ['Temporadas 1 e 2', [1], [2]], ['S01-S03', [1, 2, 3], []],
    ['1ª a 3ª Temporada', [1, 2, 3], []],
  ]
  const episodes: Array<[string, number[], number[]]> = [
    ['Episódio 04', [4], []], ['Ep 04', [4], []], ['EP04', [4], []], ['E04', [4], []], ['Episode 4', [4], []],
    ['Episódios 04 e 06', [4, 6], []], ['Episódios 04, 05 e 06', [4, 5, 6], []], ['Episodes 4 & 6', [4, 6], []],
    ['Episódio 04 e Episódio 05', [4, 5], []], ['Episódios 4 a 6', [4], [5, 6]], ['Episodes 04-06', [4], [5, 6]],
    ['Eps 04-06', [4], [5, 6]], ['- 04', [], [4]], ['- 04-06', [], [4, 5, 6]],
    ['6 Episódios', [], [1, 2, 3, 4, 5, 6, 7]], ['Completa 6 eps', [], [1, 2, 3, 4, 5, 6, 7]],
    ['Completa', [], [1, 2, 3, 4, 5, 6, 7]],
  ]
  const tails = ['', '.mkv', ' - 5.1 Dublado.mkv', ' 1080p x265 10bit', ' [Dual Áudio]']
  const fitOf = (sure: number[], likely: number[], n: number): LibraryFit => {
    if (n === 0 || sure.includes(n)) return 'yes'
    return likely.includes(n) ? 'maybe' : 'no'
  }
  const worst = (a: LibraryFit, b: LibraryFit): LibraryFit =>
    (['no', 'maybe', 'yes'] as const).find(fit => fit === a || fit === b)!
  const names = seasons.flatMap(s => episodes.flatMap(e => [' ', ' - ', ', '].flatMap(sep =>
    tails.map(tail => ({ name: `Friends (1994) - ${s[0]}${sep}${e[0]}${tail}`.replace(/[-,] - /, '- '), s, e })))))
    // "S01-S03 E04" reads as S03E04, and rightly so.
    .filter(({ name }) => !/S03\W+E04/.test(name))

  it(`reads all ${names.length} names`, () => {
    const wrong: string[] = []
    for (const { name, s, e } of names) {
      for (let season = 0; season <= 7; season++) {
        for (let episode = 0; episode <= 7; episode++) {
          const want = worst(fitOf(s[1], s[2], season), fitOf(e[1], e[2], episode))
          const fit = libraryFit(name, { title: 'Friends', aliases: [], year: 1994, season, episode })
          if (fit !== want) wrong.push(`${name} | S${season}E${episode}: ${fit}, not ${want}`)
        }
      }
    }
    expect(wrong.slice(0, 40)).toEqual([])
  }, 30_000) // thousands of names: slow on a busy machine
})

// Names come from strangers' torrents: none may freeze the page.
describe('hostile names', () => {
  const units = [' ', '1 ', '1ª ', '1 , ', '1ª , ', '1 e ', 'e1 ', 'S01E01 ', 'E01 , ', 'e01  ', '[a] ', '[] - ', '(a)._-',
    'www.a.com ', 'Episódio 1 , ', 'Temporada 1 , ', 'Temporada 1 e ', 'S1-', '1 - ', '6 eps ', '1.0.']
  it.each(units)('answers quickly to many "%s"', (unit) => {
    const started = performance.now()
    for (const [head, tail] of [['', '!'], ['Friends S01', 'x'], ['S01E01', ' Temporad']]) {
      libraryFit(head + unit.repeat(40) + tail, { title: 'Friends', aliases: [], year: 1994, season: 1, episode: 1 })
    }
    expect(performance.now() - started).toBeLessThan(500)
  })
})

describe('a second number that looks like a year', () => {
  it.each([
    ['Blade Runner', 0, 'Blade.Runner.2049.2017.1080p.mkv', 'maybe'],
    ['Blade Runner', 0, 'Blade.Runner.2049.1080p.mkv', 'maybe'],
    ['Blade Runner', 0, 'Blade Runner 2049 - 2017.mkv', 'maybe'],
    ['Blade Runner', 0, 'Blade Runner 2049 - 2160p.mkv', 'maybe'],
    ['Wonder Woman', 0, 'Wonder Woman 1984 - 2020.mkv', 'maybe'],
    ['Blade Runner', 0, 'Blade.Runner.1982.1080p.mkv', 'yes'],
    ['Blade Runner 2049', 0, 'Blade.Runner.2049.2017.1080p.mkv', 'yes'],
    ['Blade Runner 2049', 2017, 'Blade.Runner.2049.2017.1080p.mkv', 'yes'],
    ['1917', 0, '1917.2019.1080p.mkv', 'yes'],
    ['Friends', 0, 'Friends (1994-2004) S01-S10', 'yes'],
  ])('%s (%i) in %s: %s', (title, year, name, fit) => {
    expect(libraryFit(name, { title, aliases: [], year, season: 0, episode: 0 })).toBe(fit)
  })
})

// Every way of writing seasons 1 to 3, with every dash, every separator and
// every ending: the pack is never lost, and never offered for another season.
describe('a pack is never one episode', () => {
  const heads = ['S01-03', 'Season 1-3', 'S02 Completa', 'S01 – S03', 'S02 COMPLETE', 'Temporada 2 Completa', '2ª Temporada Completa', 'Temporadas 1 – 3', 'Temporadas 1 a 3', 'S01-S03', 'Seasons 1-3']
  const parts = ['26 Episódios', '26 de 26', '26/26 episódios', '[26 of 26]', '2025', '2 Áudios', '2 Legendas', '4 DVDs', 'Dual Áudio', '5.1', '10 bits', '1080p', 'PTBR', '100%', '18+', '6 canais']
  const tails = parts.flatMap(a => [a, ...parts.filter(b => b !== a).map(b => `${a}|${b}`)])
  it.each(heads.flatMap(head => [' – ', ' - ', ' '].map(by => [head, by])))('%s, joined by "%s"', (head, by) => {
    const names = tails.flatMap(tail => ['', '.mkv'].map(end => `Dark ${head}${by}${tail.replaceAll('|', by)}${end}`))
    expect(names.filter(name => seasonEpisodeFit(name, 2, 5) !== 'maybe')).toEqual([])
  })
  it.each(['S02 - 10 Episódios - 2025 1080p', 'S02 – 100% – 1080p', 'S02 – 18+', 'S02 – 6 canais', 'Season 1-3 – 2 channels', 'S02 – 10 Episódios – 2 Áudios – 2 Legendas', 'Temporadas 1 - 3 de 3', 'Temporadas 1 e 2 – 19 de 19 Episódios'])('says how many, not which: %s', name => {
    expect(seasonEpisodeFit(`Dark ${name}`, 2, 5)).toBe('maybe')
  })
  it.each(['S02E01-08 de 08', 'S02 - 1-8 de 8', 'S02 - 1-8 de 8 episódios', 'S02 - 1 - 8 de 8', 'S02 - 1-8/8', 'S02 -01-08 de 08', 'S02 - 01 - 08+ Extras', 'S02 - Episódios 01 a 08+ Extras', 'S02E01-08 – 10 Episódios', 'S02.E01-08 - 10 eps', 'S02E01-08 – 2 Áudios', 'S02 E01-08 de 08', 'S02.E01-08 de 08', 'S02 - E01-08 de 08', 'S02 Completa E01 a 08 de 08', 'S02E01-08+ Extras', 'S02E01-E08 de 08', 'S02 Completa - Episódios 01 a 08 de 08', 'S02 - Episódios 01-08 de 08', 'S02 Eps 01 – 08 de 08', 'S02 - 01 a 08 de 08', 'S02 - 01-08/08'])('a range keeps its end: %s', name => {
    expect(seasonEpisodeFit(`Dark ${name} 1080p`, 2, 5)).not.toBe('no')
    expect(seasonEpisodeFit(`Dark ${name} 1080p`, 2, 9)).toBe('no')
  })
  it.each(['Temporadas 1 – 3 – 01 a 26', 'Temporadas 1 – 3 – 01-26', 'Temporadas 1 - 3 - 01 a 26', 'Temporadas 1 – 3 – 2 canais', 'Temporadas 1 a 3 – 01 a 26', 'Seasons 1-3 - 01-26', 'Temporadas 1, 2 e 3 – 01 a 26', 'S01-S03 – 01 a 26', 'Temporada 2-10 de 10', 'S02-10 de 10'])('the seasons are read apart from what follows: %s', name => {
    expect(seasonEpisodeFit(`Dark ${name} 1080p`, 2, 5)).toBe('maybe')
  })
  it.each(['S02 - 03', 'S02 – 03 – 1080p', 'Temporada 2 - 03 - 2025', 'S02 - 03 - Complete Unknown', 'S02 Completa Episódio 3'])('still one episode: %s', name => {
    expect(seasonEpisodeFit(`Dark ${name}`, 2, 5)).toBe('no')
  })
})

describe('packs of several seasons', () => {
  const FORMS = [
    'Temporadas 1 a 3', 'Temporadas 1-3', 'Temporadas 1 - 3', 'Temporadas 1 ao 3', 'Temporadas 1 até 3', 'Temporadas 01 a 03', 'Temporada 1 a 3', 'Temporada 1-3', 'Temporada 1 até 3',
    'Seasons 1-3', 'Seasons 1 - 3', 'Seasons 1 to 3', 'Season 1-3', 'Season 1 to 3', 'S01-S03', 'S01 - S03', 'S01-03', 'S01 a S03', 'S01 até S03', 'S01 ao 03', 'S01 to S03',
    '1ª a 3ª Temporada', '1ª a 3ª Temporadas', '1ª à 3ª Temporadas', '1ª - 3ª Temporadas', '1ª-3ª Temporada', '1ª até 3ª Temporada', '1st to 3rd Season', '3 Temporadas', '3 Seasons',
    'Temporadas 1, 2 e 3', 'Temporadas 1, 2, 3', 'Temporada 1, 2 e 3', 'Season 1, 2 & 3', 'Season 1 & 2 & 3', 'Seasons 1 & 2 & 3', 'Season 1 + 2 + 3', 'Seasons 1, 2 and 3', 'Temporada 1 e 2 e 3',
    '1ª, 2ª e 3ª Temporadas', '1ª, 2ª & 3ª Temporadas', 'S01, S02 e S03', 'S01+S02+S03', 'S01 & S02 & S03', 'S01 e 02 e 03', 'Temporadas 1 a 2 e 3',
  ]
  const ENDINGS = ['', ' Completas', ' - 72 Episódios', ' - 72 eps', ' (72 Episódios)', ' 72 Episodes', ' - Dual Áudio 5.1', ' - 3 DVDs', ' - 5.1 Dual Áudio', ' - 10 bits', ' - 2.0', ' - H 264']

  const DASHES = ['-', '–', '—']
  const names = (form: string) => ['', '- '].flatMap(lead => ENDINGS.map(ending => `Friends ${lead}${form}${ending} 1080p`))
    .flatMap(name => DASHES.map(dash => name.replaceAll('-', dash)))
    .flatMap(name => [' ', '.', '_'].map(space => name.replaceAll(' ', space)))
  const fits = (name: string, seasons: number[]) => seasons.flatMap(season => [0, 3, 20].map(episode => (
    libraryFit(name, { title: 'Friends', year: 0, season, episode })
  )))

  it.each(FORMS)('%s', form => {
    expect(names(form).filter(name => fits(name, [1, 2, 3]).includes('no')), 'lost').toEqual([])
    expect(names(form).filter(name => fits(name, [4, 7]).some(fit => fit !== 'no')), 'offered').toEqual([])
  })

  it.each([
    'S02 - 10 de 10 - Cold Harbor 1080p WEB-DL.mkv', 'S02 - 10 of 10 - Cold Harbor 1080p WEB-DL.mkv', 'S02 - 10/10 - Cold Harbor.mkv', 'S02 - 10 de 10 [1080p].mkv', 'S02 - 10 de 10.mp4',
  ])('the last episode is only itself: %s', form => {
    for (const dash of DASHES) {
      const name = `Friends ${form}`.replaceAll(' - ', ` ${dash} `)
      expect(fits(name, [2]).slice(1), name).toEqual(['no', 'no'])
      expect(libraryFit(name, { title: 'Friends', year: 0, season: 2, episode: 10 })).not.toBe('no')
    }
  })

  it.each([
    'S02 - 10 de 10 episódios.mkv', 'S02 - 10 de 10 episódios - Dublado', 'S02 - 10 de 10', 'S02 - 10/10 [1080p]', 'S02 - 10 de 10 - Completa', 'S02 - 10 de 10 - 1080p WEB-DL', 'S02 - 10 de 10 - Dual Áudio', 'S02 (10 of 10) WEB-DL',
    'S02 Completa - 10 de 10 - PTBR', 'S02 Completa - 10/10 - Full HD', 'S02 - 10 de 10 - Pack Completo', 'S02 - 10 de 10 - ATVP WEB-DL', 'S02 - 10 de 10 - Netflix', 'S02 Completa - 10 de 10.mkv',
    // It could be the tenth: nothing says so, and it is not lost.
    'S02 - 10 de 10 - Cold Harbor 1080p WEB-DL', 'S02 - 10 de 10 - A Rainha Negra', 'S02 - 10 de 10 - Legacy',
  ])('all of them is the season: %s', form => {
    for (const dash of DASHES) expect(libraryFit(`Friends ${form}`.replaceAll(' - ', ` ${dash} `), { title: 'Friends', year: 0, season: 2, episode: 3 })).toBe('maybe')
  })

  it.each(['S04 - 1ª Parte', 'S04 - Parte 1', 'S04 1ª Parte', '4ª Temporada - 2ª Parte', 'S04 - 1st Part', 'S04 - 1º Volume'])('a part is no episode: %s', form => {
    for (const dash of DASHES) for (const episode of [0, 3, 9]) {
      expect(libraryFit(`Stranger Things ${form} 1080p`.replaceAll('-', dash), { title: 'Stranger Things', year: 0, season: 4, episode })).not.toBe('no')
    }
  })
})
