import { describe, expect, it } from 'vitest'
import type { SidecarSubtitle } from '../api/subtitles'
import { pickSidecar } from './sidecarEpisode'

const sub = (path: string, index: number, language = 'pt') =>
  ({ index, path, size: 1, language, format: path.split('.').pop() } as SidecarSubtitle)

describe('pickSidecar', () => {
  it.each([
    // [case, open video, sidecars in the server's order, picked path]
    ['this episode', 'Serie.S01E01.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], 'Serie.S01E01.pt.srt'],
    ['another episode listed first', 'Serie.S01E02.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], 'Serie.S01E02.pt.srt'],
    ['the video has more in its name', 'Serie.S01E02.1080p.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], 'Serie.S01E02.pt.srt'],
    ['another SxxEyy only', 'Serie.S01E01.mkv', ['Serie.S01E02.pt.srt'], undefined],
    ['another 1x02 only', 'Serie.1x01.mkv', ['Serie.1x02.pt.srt'], undefined],
    ['another T01E02 only', 'Serie.T01E01.mkv', ['Serie.T01E02.srt'], undefined],
    ['the same episode in two conventions', 'Serie.1x01.mkv', ['serie.s01e01.pt.srt'], 'serie.s01e01.pt.srt'],
    ['a bare number, by name', 'Anime - 02.mkv', ['Anime - 01.pt.srt', 'Anime - 02.pt.srt'], 'Anime - 02.pt.srt'],
    ['no mark at all', 'Serie.S01E01.mkv', ['pt.srt'], 'pt.srt'],
    ['a range in the folder of a local video', '/tv/Serie.S01E01-E10/Serie.S01E02.mkv', ['Serie.S01E02.pt.srt', 'Serie.S01E01.pt.srt'], 'Serie.S01E02.pt.srt'],
    ['a range in a shared folder, Subs apart', 'Serie.S01E01-E10/Serie.S01E02.mkv', ['Serie.S01E01-E10/Subs/S01E02.pt.srt'], 'Serie.S01E01-E10/Subs/S01E02.pt.srt'],
    ['a range in a shared folder, another episode', 'Serie.S01E01-E10/Serie.S01E01.mkv', ['Serie.S01E01-E10/Subs/S01E02.pt.srt'], undefined],
    ['this episode in Subs, another listed first', 'T/Serie.S01E02.mkv', ['T/Subs/Serie.S01E01.pt.srt', 'T/Subs/Serie.S01E02.pt.srt'], 'T/Subs/Serie.S01E02.pt.srt'],
    ['the same in Subs, longer video name', 'T/Serie.S01E02.1080p.mkv', ['T/Legendas/Serie.S01E01.pt.srt', 'T/Legendas/Serie.S01E02.pt.srt'], 'T/Legendas/Serie.S01E02.pt.srt'],
    ['a double episode in Subs, only close ones', 'T/Serie.S01E02-E03.mkv', ['T/Subs/Serie.S01E01.pt.srt', 'T/Subs/Serie.S01E02.pt.srt', 'T/Subs/Serie.S01E02-E03.pt.sdh.srt'], 'T/Subs/Serie.S01E02-E03.pt.sdh.srt'],
    ['a double episode, the single one listed first', 'Serie.S01E02-E03.mkv', ['Serie.S01E02.pt.srt', 'Serie.S01E02-E03.pt.sdh.srt'], 'Serie.S01E02-E03.pt.sdh.srt'],
    ['a forced double in Portuguese', 'Serie.S01E02-E03.mkv', ['Serie.S01E02-E03.pt.forçada.srt'], undefined],
    ['a double episode, the single one only', 'Serie.S01E02-E03.mkv', ['Serie.S01E02.pt.srt'], undefined],
    ['a double episode, a subtitle with no mark', 'Serie.S01E02-E03.mkv', ['pt.srt'], 'pt.srt'],
    ['a quality after a dash is no episode', 'Serie.S01E02 - 4K.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], 'Serie.S01E02.pt.srt'],
    ['a bit depth after a dash is no episode', 'Serie.S01E02 - 10bit.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], 'Serie.S01E02.pt.srt'],
    ['a double episode written short', 'Serie.S01E02-03.mkv', ['Serie.S01E01.pt.srt', 'Serie.S01E02.pt.srt'], undefined],
    ['the Subs of another folder', 'T/Serie.S01E02.mkv', ['T/Serie.S01E01.pt.srt', 'U/Subs/Serie.S01E02.pt.srt'], undefined],
    ['the server knows the season folder', 'S02/01 [1080p].mkv', ['S02/01.pt.srt', 'S01/S01E01.pt.srt'], 'S02/01.pt.srt'],
    ['the same name in the wrong season folder', 'S02/01.mkv', ['S02/S02E01.pt.srt', 'S01/01.pt.srt'], 'S02/S02E01.pt.srt'],
    ['a double episode, not the single one', 'Serie.S01E01-E02.mkv', ['Serie.S01E01-E02.pt.sdh.srt', 'Serie.S01E01.pt.srt'], 'Serie.S01E01-E02.pt.sdh.srt'],
    ['an extended cut, not the plain one', 'Serie.S01E01.Extended.mkv', ['Serie.S01E01.Extended.pt.sdh.srt', 'Serie.S01E01.pt.srt'], 'Serie.S01E01.Extended.pt.sdh.srt'],
    ['a picture size is no episode', 'Serie.1920x1080.mkv', ['Serie.1280x720.pt.srt'], 'Serie.1280x720.pt.srt'],
    ['a codec after the audio channels is no episode', 'Film.5.1x264.mkv', ['Film.1x265.pt.srt'], 'Film.1x265.pt.srt'],
  ])('picks for the open video: %s', (_, video, sidecars, picked) => {
    expect(pickSidecar(sidecars.map((p, i) => sub(p, i)), video)?.path).toBe(picked)
  })

  it.each([
    ['nothing else', 'Film.mkv', ['Film.pt.ass'], undefined],
    ['the same one in another format', 'Anime - 01.mkv', ['Anime - 01.pt.ass', 'Anime - 02.pt.srt', 'Anime - 01.pt.srt'], 'Anime - 01.pt.srt'],
    ['language spelt otherwise', 'x.mkv', ['Film.pt.ass', 'Film.por.srt'], 'Film.por.srt'],
    ['another episode', 'Serie.S01E01.mkv', ['Serie.S01E01.pt.ass', 'Serie.S01E02.pt.srt'], undefined],
    ['another bare number', '/a/Anime - 01.mkv', ['Anime - 01.pt.ass', 'Anime - 02.pt.srt'], undefined],
    ['another bare number, longer video names', 'Anime - 01 [1080p].mkv', ['Anime - 01.pt.ass', 'Anime - 02.pt.srt'], undefined],
    ['another season', 'S02/01 [1080p].mkv', ['S02/01.pt.ass', 'S01/S01E01.pt.srt'], undefined],
    ['the same name in another folder', 'S1/01.mkv', ['S1/01.pt.ass', 'Other/01.pt.srt'], undefined],
    ['another show, same episode', '/a/Fallout.S01E01.mkv', ['Fallout.S01E01.pt.ass', 'Andor.S01E01.pt.srt'], undefined],
    ['another part of the episode', 'Show.S01E01.Part1.mkv', ['Show.S01E01.Part1.pt.ass', 'Show.S01E01.Part2.pt.srt'], undefined],
    ['a sequel', '/a/Alien.mkv', ['Alien.PT-BR.ass', 'Alien.Romulus.PT-BR.srt', 'Alien 3.pt.srt'], undefined],
    ['forced lines only', 'Film.mkv', ['Film.pt.ass', 'Film.pt.forced.srt'], undefined],
    ['the full one after the forced one', 'Film.mkv', ['Film.pt.ass', 'Film.pt.forced.srt', 'Film.pt.srt'], 'Film.pt.srt'],
  ])('a first choice in an unusable format gives way only to itself: %s', (_, video, sidecars, picked) => {
    expect(pickSidecar(sidecars.map((p, i) => sub(p, i)), video)?.path).toBe(picked)
  })

  it('only considers Portuguese and tolerates an empty answer', () => {
    expect(pickSidecar([sub('Film.en.srt', 1, 'en')], 'Film.mkv')).toBeUndefined()
    expect(pickSidecar(null, 'Film.mkv')).toBeUndefined()
  })
})
