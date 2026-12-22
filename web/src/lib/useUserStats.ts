import { useCallback, useEffect, useState } from 'react'
import { statsGet, type UserStats } from '../api/client'

export type StatsFailure = 'forbidden' | 'network' | 'server'

type StatsState = {
  stats: UserStats | null
  updatedAt: number
  loading: boolean
  failure: StatsFailure | null
}

function failureKind(err: unknown): StatsFailure {
  const response = (err as { response?: { status?: number } } | null)?.response
  if (response?.status === 403) return 'forbidden'
  return (err as { isInvalidStats?: boolean } | null)?.isInvalidStats || response ? 'server' : 'network'
}

// A proxy or SPA fallback can answer 200 with something that is not statistics.
async function loadStats(): Promise<UserStats> {
  const data = await statsGet()
  if (!data?.library || !data.downloads || !data.watchlists) {
    throw Object.assign(new Error('invalid statistics response'), { isInvalidStats: true })
  }
  return data
}

/** Loads the personal statistics; a failed refresh keeps the last good ones. */
export function useUserStats() {
  const [state, setState] = useState<StatsState>({ stats: null, updatedAt: 0, loading: true, failure: null })

  const reload = useCallback(async () => {
    setState(prev => ({ ...prev, loading: true }))
    try {
      const stats = await loadStats()
      setState({ stats, updatedAt: Date.now(), loading: false, failure: null })
    } catch (err) {
      const failure = failureKind(err)
      // Losing access is not an outdated refresh: the data must go away.
      setState(prev => ({ ...prev, stats: failure === 'forbidden' ? null : prev.stats, loading: false, failure }))
    }
  }, [])

  useEffect(() => { void reload() }, [reload])

  return { ...state, reload }
}
