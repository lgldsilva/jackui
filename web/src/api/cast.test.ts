import { beforeEach, describe, expect, it, vi } from 'vitest'
import { castAdminDelete, castAdminList, castAdminSave, castCommand, castDevices, castGet, castStart, castStop } from './cast'

const http = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() }))
vi.mock('./http', () => ({ api: http }))

beforeEach(() => { Object.values(http).forEach(f => f.mockReset().mockResolvedValue({ data: {} })) })

describe('cast API', () => {
  it('reads empty lists as empty', async () => {
    expect(await castDevices()).toEqual([])
    http.get.mockResolvedValue({ data: { enabled: true, devices: null } })
    expect(await castAdminList()).toEqual({ enabled: true, devices: [] })
  })

  it('drives a session', async () => {
    const body = { deviceId: 1, infoHash: 'h', fileIndex: 0, position: 3 }
    await castStart(body)
    expect(http.post).toHaveBeenLastCalledWith('/cast/sessions', body)
    await castGet('s')
    expect(http.get).toHaveBeenLastCalledWith('/cast/sessions/s')
    await castCommand('s', 'pause')
    expect(http.post).toHaveBeenLastCalledWith('/cast/sessions/s/command', { action: 'pause', position: 0 })
    await castStop('s')
    expect(http.delete).toHaveBeenLastCalledWith('/cast/sessions/s')
  })

  it('creates without an id and updates with one', async () => {
    const d = { id: 0, name: 'a', location: 'l', users: [1], version: 'v1' }
    const body = { name: 'a', location: 'l', users: [1], version: 'v1', verify: false }
    await castAdminSave(d)
    expect(http.post).toHaveBeenLastCalledWith('/admin/cast/devices', body)
    await castAdminSave({ ...d, id: 4 })
    expect(http.put).toHaveBeenLastCalledWith('/admin/cast/devices/4', body)
    await castAdminDelete(4)
    expect(http.delete).toHaveBeenLastCalledWith('/admin/cast/devices/4')
  })
})
