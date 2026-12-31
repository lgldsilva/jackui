import { describe, expect, it, vi, beforeEach } from 'vitest'

const postMock = vi.hoisted(() => vi.fn())
const getMock = vi.hoisted(() => vi.fn())

vi.mock('./http', () => ({
  api: {
    post: (...a: unknown[]) => postMock(...a),
    get: (...a: unknown[]) => getMock(...a),
  },
}))

import { tmdbTitleImdbId, tmdbTitles } from './tmdb'

describe('tmdbTitles / tmdbTitleImdbId', () => {
  beforeEach(() => {
    postMock.mockReset()
    getMock.mockReset()
  })

  it('posts to /tmdb/titles with only valid kind and positive year', async () => {
    postMock.mockResolvedValueOnce({ data: [] })
    const ac = new AbortController()
    await tmdbTitles({ query: 'Duna', year: 0, kind: 'unknown' }, ac.signal)
    expect(postMock).toHaveBeenCalledWith('/tmdb/titles', { query: 'Duna' }, { signal: ac.signal })

    postMock.mockResolvedValueOnce({ data: [] })
    await tmdbTitles({ query: 'Ruptura', year: 2022, kind: 'tv' }, ac.signal)
    expect(postMock).toHaveBeenCalledWith(
      '/tmdb/titles',
      { query: 'Ruptura', year: 2022, kind: 'tv' },
      { signal: ac.signal },
    )
  })

  it('gets /tmdb/titles/:kind/:id/imdb and returns imdbId string', async () => {
    getMock.mockResolvedValueOnce({ data: { imdbId: 'tt1160419' } })
    const ac = new AbortController()
    await expect(tmdbTitleImdbId('movie', 438631, ac.signal)).resolves.toBe('tt1160419')
    expect(getMock).toHaveBeenCalledWith('/tmdb/titles/movie/438631/imdb', { signal: ac.signal })
  })
})
