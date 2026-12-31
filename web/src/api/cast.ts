import { api } from './http'

// ── Play on a TV (docs/TV_CAST.md) ───────────────────────────────────────────

export type CastSession = {
  id: string
  deviceId: number
  device: string
  infoHash: string
  fileIndex: number
  title: string
  state: 'starting' | 'playing' | 'paused' | 'ended'
  position: number
  duration: number
  notice?: string
  reason?: string
}

/** session shows to its owner and to administrators; mine tells them apart. */
export type CastDevice = { id: number; name: string; busy: boolean; session?: CastSession; mine?: boolean }

export type CastStart = {
  deviceId: number
  infoHash: string
  fileIndex: number
  position: number
  sidecarIndex?: number
  subtitleFileId?: string
  /** Positive delays the subtitle, negative advances it; whole milliseconds. */
  subtitleOffsetMs?: number
}

/** The TVs the caller may use; empty where the feature is off. */
export const castDevices = async (): Promise<CastDevice[]> => {
  const { data } = await api.get<{ devices: CastDevice[] | null }>('/cast/devices')
  return data.devices ?? []
}

export const castStart = async (body: CastStart): Promise<CastSession> =>
  (await api.post<CastSession>('/cast/sessions', body)).data

export const castGet = async (id: string): Promise<CastSession> =>
  (await api.get<CastSession>(`/cast/sessions/${id}`)).data

export const castCommand = async (id: string, action: 'pause' | 'resume' | 'seek', position = 0): Promise<void> => {
  await api.post(`/cast/sessions/${id}/command`, { action, position })
}

export const castStop = async (id: string): Promise<void> => {
  await api.delete(`/cast/sessions/${id}`)
}

export type CastAdminDevice = { id: number; name: string; location: string; host: string; udn: string; users: number[]; version: string }

export const castAdminList = async (): Promise<{ enabled: boolean; devices: CastAdminDevice[] }> => {
  const { data } = await api.get<{ enabled: boolean; devices: CastAdminDevice[] | null }>('/admin/cast/devices')
  return { enabled: data.enabled, devices: data.devices ?? [] }
}

/** Without a location the TV keeps the address the server has. The version is
 * the one the edited TV was read with: the server refuses an edit of an older one. */
export const castAdminSave = async (d: Pick<CastAdminDevice, 'id' | 'name' | 'users'> & { location?: string; version?: string }, verify = false): Promise<CastAdminDevice> => {
  const body = { name: d.name, location: d.location, users: d.users, version: d.version, verify }
  const { data } = d.id
    ? await api.put<CastAdminDevice>(`/admin/cast/devices/${d.id}`, body)
    : await api.post<CastAdminDevice>('/admin/cast/devices', body)
  return data
}

export const castAdminDelete = async (id: number): Promise<void> => {
  await api.delete(`/admin/cast/devices/${id}`)
}
