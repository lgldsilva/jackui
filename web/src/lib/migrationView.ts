// Pure view rules for the encryption migration card (unit-tested; no React).
import type { MigrationState, MigrationStatus } from '../api/encMigration'

export type MigrationAction = 'start' | 'resume' | 'restart' | 'pause' | null

// primaryAction is the one button a mount's row offers in its state.
export function primaryAction(state: MigrationState): MigrationAction {
  switch (state) {
    case 'idle': return 'start'
    case 'running': return 'pause'
    case 'paused':
    case 'failed': return 'resume'
    case 'completed': return 'restart'
    default: return null
  }
}

// progressPercent prefers bytes (files vary wildly in size) and falls back to
// files; it is 100 for a completed job and never exceeds 100.
export function progressPercent(s: Pick<MigrationStatus, 'state' | 'bytesDone' | 'bytesTotal' | 'filesDone' | 'filesTotal'>): number {
  if (s.state === 'completed') return 100
  const [done, total] = s.bytesTotal > 0 ? [s.bytesDone, s.bytesTotal] : [s.filesDone, s.filesTotal]
  if (total <= 0) return 0
  return Math.min(100, Math.max(0, Math.floor((done / total) * 100)))
}

// anyRunning tells the card to keep polling.
export function anyRunning(list: MigrationStatus[]): boolean {
  return list.some((s) => s.state === 'running')
}

export const STATE_KEYS: Record<MigrationState, string> = {
  idle: 'encMigration.state_idle',
  running: 'encMigration.state_running',
  paused: 'encMigration.state_paused',
  completed: 'encMigration.state_completed',
  failed: 'encMigration.state_failed',
}

export const ACTION_KEYS: Record<Exclude<MigrationAction, null>, string> = {
  start: 'encMigration.start',
  resume: 'encMigration.resume',
  restart: 'encMigration.restart',
  pause: 'encMigration.pause',
}
