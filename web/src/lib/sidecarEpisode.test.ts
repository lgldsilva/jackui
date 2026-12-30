import { describe, expect, it } from 'vitest'
import { pickSidecar, sidecarFitsVideo } from './sidecarEpisode'

describe('sidecarFitsVideo', () => {
  it.each([
    // [case, selected video, other videos, sidecar, fits]
    ['same SxxEyy', 'Serie.S01E01.mkv', ['Serie.S01E02.mkv'], 'Serie.S01E01.pt.srt', true],
    ['another SxxEyy', 'Serie.S01E01.mkv', ['Serie.S01E02.mkv'], 'Serie.S01E02.pt.srt', false],
    ['another 1x02', 'Serie.1x01.mkv', ['Serie.1x02.mkv'], 'Serie.1x02.pt.srt', false],
    ['another 1x02 whose video is absent', 'Serie.1x01.mkv', [], 'Serie.1x02.pt.srt', false],
    ['same episode, two conventions', 'Serie.1x01.mkv', [], 'serie.s01e01.pt.srt', true],
    ['T01E02, Portuguese season mark', 'Serie.T01E01.mkv', [], 'Serie.T01E02.srt', false],
    ['episodes with no season mark', 'Anime - 01.mkv', ['Anime - 02.mkv'], 'Anime - 02.pt.srt', false],
    ['one stem is the start of another', 'Ep 1.mkv', ['Ep 10.mkv'], 'Ep 10.pt.srt', false],
    ['a longer title', 'Film Part 2.mkv', ['Film.mkv'], 'Film Part 2.srt', true],
    ['a longer title whose video has more in its name', 'Alien.Romulus.1080p.mkv', ['Alien.mkv'], 'Alien.Romulus.pt-BR.srt', true],
    ['language and kind after the name', 'Ep 1.mkv', ['Ep 2.mkv'], 'Ep 2.pt-BR.forced.srt', false],
    ['no mark at all', 'Serie.S01E01.mkv', [], 'pt.srt', true],
    ['range in the folder, local bare names', '/tv/Serie.S01E01-E10/Serie.S01E02.mkv', [], 'Serie.S01E02.pt.srt', true],
    ['range in the folder, another episode', '/tv/Serie.S01E01-E10/Serie.S01E02.mkv', [], 'Serie.S01E01.pt.srt', false],
    ['range in a shared folder, unmarked sidecar', 'S01E01-E10/Serie.S01E02.mkv', [], 'S01E01-E10/pt.srt', true],
    ['range folder that reads like another video, this episode', 'Serie.S01E01-E10/Serie.S01E02.mkv', ['Serie.S01E01-E10/Serie.S01E01.mkv'], 'Serie.S01E01-E10/Subs/S01E02.pt.srt', true],
    ['range folder that reads like the video, another episode', 'Serie.S01E01-E10/Serie.S01E01.mkv', ['Serie.S01E01-E10/Serie.S01E02.mkv'], 'Serie.S01E01-E10/Subs/S01E02.pt.srt', false],
    ['shared folder that reads like another video, unmarked names', 'Anime 1-12/Anime 2.mkv', ['Anime 1-12/Anime 1.mkv'], 'Anime 1-12/Subs/pt.srt', true],
    ['shared folder that reads like another video, by name', 'Anime 1-12/Anime 2.mkv', ['Anime 1-12/Anime 1.mkv'], 'Anime 1-12/Subs/Anime 2.pt.srt', true],
    ['one folder per episode', 'S01E01/serie.mkv', ['S01E02/serie.mkv'], 'S01E02/pt.srt', false],
    ['same names, one folder per season', 'S1/01.mkv', ['S2/01.mkv'], 'S2/01.pt.srt', false],
    ['same names, sidecars apart', 'S1/01.mkv', ['S2/01.mkv'], 'Subs/01.pt.srt', true],
    ['Subs folder named after another video', 'Serie.S01E01.mkv', ['Serie.S01E02.mkv'], 'Subs/Serie.S01E02/2_por.srt', false],
    ['picture size is no episode', 'Serie.1920x1080.mkv', [], 'Serie.1280x720.pt.srt', true],
    ['codec after the audio channels is no episode', 'Film.5.1x264.mkv', [], 'Film.1x265.pt.srt', true],
  ])('%s', (_, selected, others, sidecar, fits) => {
    expect(sidecarFitsVideo(sidecar, selected, [selected, ...others])).toBe(fits)
  })
})

describe('pickSidecar', () => {
  const sub = (path: string, index: number, language = 'pt') =>
    ({ index, path, size: 1, language, format: path.split('.').pop() as 'srt' })
  it.each([
    // [case, videos (the first is open), sidecars in the server's order, picked path]
    ['a bare number, only the open video known', ['/a/Anime - 01.mkv'], ['Anime - 01.pt.ass', 'Anime - 02.pt.srt'], undefined],
    ['a bare number, videos with a picture size', ['Anime - 01 [1080p].mkv', 'Anime - 02 [1080p].mkv'], ['Anime - 01.pt.ass', 'Anime - 02.pt.srt'], undefined],
    ['the same subtitle in another format', ['/a/Anime - 01.mkv'], ['Anime - 01.pt.ass', 'Anime - 02.pt.srt', 'Anime - 01.pt.srt'], 'Anime - 01.pt.srt'],
    ['the same subtitle, language spelt otherwise', ['x.mkv'], ['Film.pt.ass', 'Film.por.srt'], 'Film.por.srt'],
    ['a sequel is not the film', ['/a/Film.mkv'], ['Film.pt.ass', 'Film 2.pt.srt'], undefined],
    ['a sequel named by a word', ['/a/Alien.mkv'], ['Alien.PT-BR.ass', 'Alien.Romulus.PT-BR.srt'], undefined],
    ['the same episode number of another show', ['/a/Fallout.S01E01.mkv'], ['Fallout.S01E01.pt.ass', 'Andor.S01E01.pt.srt'], undefined],
    ['another part of the episode', ['Show.S01E01.Part1.mkv', 'Show.S01E01.Part2.mkv'], ['Show.S01E01.Part1.pt.ass', 'Show.S01E01.Part2.pt.srt'], undefined],
    ['the same name in another folder', ['S1/01.mkv'], ['S1/01.pt.ass', 'Other/01.pt.srt'], undefined],
    ['a longer title listed first', ['Alien.Romulus.1080p.mkv', 'Alien.mkv'], ['Alien.Romulus.pt.srt', 'Zeta.pt.srt'], 'Alien.Romulus.pt.srt'],
    ['a readable first choice', ['/a/Anime - 01.mkv'], ['Anime - 01.pt.srt', 'Anime - 02.pt.srt'], 'Anime - 01.pt.srt'],
    ['another episode listed first', ['S01E02.mkv'], ['S01E01.pt.srt', 'S01E02.pt.srt'], 'S01E02.pt.srt'],
  ])('%s', (_, videos, sidecars, picked) => {
    expect(pickSidecar(sidecars.map((p, i) => sub(p, i)), videos[0], videos)?.path).toBe(picked)
  })

  it('only considers Portuguese and tolerates an empty answer', () => {
    expect(pickSidecar([sub('Film.en.srt', 1, 'en')], 'Film.mkv', [])).toBeUndefined()
    expect(pickSidecar(null, 'Film.mkv', [])).toBeUndefined()
  })
})
