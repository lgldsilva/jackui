import { describe, expect, it } from 'vitest'
import { sidecarFitsVideo } from './sidecarEpisode'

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
    ['longest stem wins', 'Film Part 2.mkv', ['Film.mkv'], 'Film Part 2.srt', true],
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
