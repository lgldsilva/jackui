import { api, fetchMediaToken, withToken } from './http'
import { adminListUsers } from './auth'
import { getMounts, type LocalEntry, type LocalMount } from './local'

export const FOLDER_ACTIONS = [
  'list', 'play', 'export', 'upload', 'create', 'edit', 'rename', 'move', 'delete', 'share', 'drive',
] as const
export type FolderAction = typeof FOLDER_ACTIONS[number]
export type Rule = { path: string; actions: FolderAction[]; deny: boolean }
export type Resource = { userId: number; mount: string; rules: Rule[]; version: number }
export type Share = {
  id: number; username: string; mount: string; path: string; actions: FolderAction[]; incoming: boolean
}

const resources = '/admin/permissions/resources'

export async function loadResources() {
  const [users, mounts, response] = await Promise.all([
    adminListUsers(), getMounts(), api.get<Resource[]>(resources),
  ])
  return {
    users: users.filter(u => u.status === 'active'),
    mounts: mounts.filter(m => !m.userSubpath).map(m => m.name),
    resources: response.data ?? [],
  }
}

export async function saveResource(resource: Resource) {
  return (await api.put<Resource>(resources, resource)).data
}

// Do not reuse a stale mount selection when an admin changes its audience.
export async function privateMounts() {
  const { data } = await api.get<LocalMount[]>('/local/mounts')
  return (data ?? []).filter(m => m.userSubpath).map(m => m.name)
}

export async function loadShares() {
  return (await api.get<Share[]>('/shares')).data ?? []
}

export async function shareFolder(input: Pick<Share, 'username' | 'mount' | 'path'>) {
  await api.post('/shares', { ...input, actions: ['list', 'play'] })
}

export async function revokeShare(id: number) {
  await api.delete(`/shares/${id}`)
}

export async function sharedFiles(endpoint: string, path: string) {
  const { data } = await api.get<Pick<LocalEntry, 'name' | 'isDir' | 'isPlayable'>[]>(`${endpoint}/files`, { params: { path } })
  return data ?? []
}

export async function sharedMedia(endpoint: string, path: string) {
  const token = await fetchMediaToken()
  if (!token) throw new Error('Missing media token')
  return withToken(`/api${endpoint}/media?path=${encodeURIComponent(path)}`, token)
}
