import { useEffect, useState } from 'react'
import { searchSeries, type TmdbMatch } from '../api/tmdb'

/** Typing pause before asking, in ms. */
const PAUSE = 350

export type SeriesSearch = { state: 'idle' | 'searching' | 'failed' } | { state: 'found'; series: TmdbMatch[] }
type Answer = { name: string; series?: TmdbMatch[] }

/** The TV shows called name, looked up once the typing stops. Only the answer
 * about the name on screen is ever shown. */
export function useSeriesSearch(text: string): SeriesSearch {
  const name = text.trim()
  const [answer, setAnswer] = useState<Answer>()
  useEffect(() => {
    if (!name) return
    const request = new AbortController()
    const timer = setTimeout(() => {
      searchSeries(name, request.signal).then(
        series => { if (!request.signal.aborted) setAnswer({ name, series }) },
        () => { if (!request.signal.aborted) setAnswer({ name }) },
      )
    }, PAUSE)
    // Asked again later, the same name starts over too.
    return () => { clearTimeout(timer); request.abort(); setAnswer(undefined) }
  }, [name])
  if (!name) return { state: 'idle' }
  if (answer?.name !== name) return { state: 'searching' }
  return answer.series ? { state: 'found', series: answer.series } : { state: 'failed' }
}
