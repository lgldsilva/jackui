import { api } from './http'

export type SeedGoal = {
  infoHash: string
  generation: number
  state: 'downloading' | 'seeding' | 'stopped' | 'fulfilled'
  eligibility: 'possible' | 'confirmed'
  historyUnknown: boolean
  remainingSeconds: number
  remainingRatio: number | null
  reason: '' | 'paused' | 'archived' | 'seed_stopped' | 'seed_not_requested' | 'download_error' | 'missing_files' | 'drive_failed' | 'unknown'
  stoppedSince: string | null
  alertLevel: 0 | 1 | 2
  removedAt: string | null
}

export async function fetchSeedGoals() {
  const { data } = await api.get<SeedGoal[]>('/downloads/seed-goals', { timeout: 5000 })
  return new Map(data.map(g => [g.infoHash.toLowerCase(), g]))
}
