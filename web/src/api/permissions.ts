import { api } from './http'

// Operation keys of the access policy (contract shared with Go and Android:
// internal/access/policy.go). Order matters for display.
export const PERMISSION_KEYS = [
  'play', 'search', 'stream', 'downloads', 'files', 'export',
  'lists', 'history', 'share', 'drive', 'watch', 'admin',
] as const
export type PermissionKey = typeof PERMISSION_KEYS[number]

// {role, version, active, permissions, overrides}: overrides absent = inherit,
// true = allow (within the profile ceiling), false = block.
export interface PermissionView {
  role: 'admin' | 'user' | 'guest'
  version: number
  active: boolean
  permissions: Partial<Record<PermissionKey, boolean>>
  overrides: Partial<Record<PermissionKey, boolean>>
}

export interface PermissionPreviewUser {
  id: number
  username: string
  role: string
  status?: string
  changes: string[]
}

export interface PermissionPreview {
  digest: string
  active: boolean
  users: PermissionPreviewUser[]
}

export async function myPermissions(): Promise<PermissionView> {
  const { data } = await api.get<PermissionView>('/auth/me/permissions')
  return data
}

export async function userPermissions(id: number): Promise<PermissionView> {
  const { data } = await api.get<PermissionView>(`/auth/users/${id}/permissions`)
  return data
}

export async function saveUserPermissions(id: number, overrides: PermissionView['overrides'], version: number): Promise<PermissionView> {
  const { data } = await api.put<PermissionView>(`/auth/users/${id}/permissions`, { overrides, version })
  return data
}

export async function permissionPreview(): Promise<PermissionPreview> {
  const { data } = await api.get<PermissionPreview>('/admin/permissions/preview')
  return data
}

export async function activatePermissions(digest: string): Promise<PermissionPreview> {
  const { data } = await api.post<PermissionPreview>('/admin/permissions/activate', { digest })
  return data
}
