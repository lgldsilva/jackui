// Transmission-style controls (pause/resume/priority/limits/viewer).
// Extracted from stream.ts (R3 follow-up).
import { api } from './http'
import type { StreamLimits, StreamPriority, TorrentInfo } from './stream-types'

export const streamActive = async (): Promise<TorrentInfo[]> => {
  const { data } = await api.get<TorrentInfo[]>('/stream/active')
  return data || []
}

export const streamPause = async (hash: string): Promise<void> => {
  await api.post(`/stream/${hash}/pause`)
}

export const streamResume = async (hash: string): Promise<void> => {
  await api.post(`/stream/${hash}/resume`)
}

export const streamSetPriority = async (hash: string, priority: StreamPriority): Promise<void> => {
  await api.post(`/stream/${hash}/priority`, { priority })
}

export const streamSetFilePriority = async (hash: string, fileIdx: number, priority: 'none' | 'low' | 'normal' | 'high'): Promise<void> => {
  await api.post(`/stream/${hash}/files/${fileIdx}/priority`, { priority })
}

export const streamPauseAll = async (): Promise<{ paused: number }> => {
  const { data } = await api.post<{ paused: number }>('/stream/active/pause')
  return data
}

export const streamResumeAll = async (): Promise<{ resumed: number }> => {
  const { data } = await api.post<{ resumed: number }>('/stream/active/resume')
  return data
}

export const streamGetLimits = async (): Promise<StreamLimits> => {
  const { data } = await api.get<StreamLimits>('/stream/limits')
  return data
}

export const streamSetLimits = async (limits: Partial<Pick<StreamLimits, 'down' | 'up'>>): Promise<StreamLimits> => {
  const { data } = await api.post<StreamLimits>('/stream/limits', limits)
  return data
}

export const streamPrefetch = async (hash: string, fileIdx: number): Promise<void> => {
  try {
    await api.post(`/stream/prefetch/${hash}/${fileIdx}`)
  } catch {
    // Silent: prefetch is best-effort.
  }
}

// The axios instance has no default timeout, and the lease hook chains the
// close after the open — a request that never settles would hold that chain
// (and the pending release) forever. Both viewer calls get this bound.
export const VIEWER_REQUEST_TIMEOUT_MS = 15_000

// playback (optional) is this acquisition's id (?playback=). The backend keys
// the lease by user + id, so each acquisition is released exactly once and a
// duplicate or foreign DELETE is a no-op.
export const streamViewerOpen = async (hash: string, playback?: string): Promise<void> => {
  await api.post(`/stream/${hash}/viewer`, undefined, { params: playback ? { playback } : undefined, timeout: VIEWER_REQUEST_TIMEOUT_MS })
}

export const streamViewerClose = async (hash: string, playback?: string): Promise<void> => {
  await api.delete(`/stream/${hash}/viewer`, { params: playback ? { playback } : undefined, timeout: VIEWER_REQUEST_TIMEOUT_MS })
}
