import { api } from './http'

// Watch folder (backend: JACKUI_WATCH_*): Drive drops under _paused/_review
// wait here until their owner starts or discards them.

export type WatchHeldItem = {
  id: number
  name: string
  alias: string
  subdir: string
  size: number
  files: number
  hold: 'paused' | 'review' | string
  seed: boolean
  starting: boolean
  createdAt: string
}

export const listWatchHeld = async (): Promise<WatchHeldItem[]> => {
  const { data } = await api.get<{ items: WatchHeldItem[] | null }>('/watch/held')
  return data.items ?? []
}

export const startWatchHeld = async (id: number): Promise<void> => {
  await api.post(`/watch/held/${id}/start`)
}

export const discardWatchHeld = async (id: number): Promise<void> => {
  await api.delete(`/watch/held/${id}`)
}
