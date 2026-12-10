// Admin migration of a plaintext library into an encrypted mount
// (/api/enc/migration). The job lives in the database and runs on whichever
// instance holds its lease; any instance answers status, start and pause.
import { api } from './http'

export type MigrationState = 'idle' | 'running' | 'paused' | 'completed' | 'failed'

export type MigrationStatus = {
  mount: string
  jobId?: string
  state: MigrationState
  filesTotal: number
  filesDone: number
  bytesTotal: number
  bytesDone: number
  current?: string
  error?: string
  // Only with withLegacy: plaintext files (and bytes) still on the mount.
  legacyFiles?: number
  legacyBytes?: number
}

const mountQuery = (mount: string, withLegacy: boolean) => {
  const q = new URLSearchParams({ mount })
  if (withLegacy) q.set('legacy', '1')
  return q.toString()
}

// listMigrations returns one status per configured encrypted mount. A server
// without the route (404) or a non-admin (403) reads as "no migrations".
export const listMigrations = async (): Promise<MigrationStatus[]> => {
  try {
    const { data } = await api.get<MigrationStatus[]>('/enc/migration')
    return Array.isArray(data) ? data : []
  } catch (e: unknown) {
    const status = (e as { response?: { status?: number } })?.response?.status
    if (status === 404 || status === 403) return []
    throw e
  }
}

// getMigration returns one mount's status; withLegacy walks the mount to
// count the plaintext files left (slower on big or remote mounts).
export const getMigration = async (mount: string, withLegacy = false): Promise<MigrationStatus> => {
  const { data } = await api.get<MigrationStatus>(`/enc/migration?${mountQuery(mount, withLegacy)}`)
  return data
}

// startMigration starts, resumes (paused/failed) or restarts (completed).
export const startMigration = async (mount: string): Promise<MigrationStatus> => {
  const { data } = await api.post<MigrationStatus>('/enc/migration', { mount })
  return data
}

export const pauseMigration = async (mount: string): Promise<MigrationStatus> => {
  const { data } = await api.post<MigrationStatus>('/enc/migration/pause', { mount })
  return data
}
