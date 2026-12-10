import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from './http'
import { getMigration, listMigrations, pauseMigration, startMigration } from './encMigration'

afterEach(() => vi.restoreAllMocks())

const st = { mount: 'My Media', state: 'idle', filesTotal: 0, filesDone: 0, bytesTotal: 0, bytesDone: 0 }

describe('encMigration api', () => {
  it('lists the migrations', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [st] })
    expect(await listMigrations()).toEqual([st])
    expect(get).toHaveBeenCalledWith('/enc/migration')
  })

  it('reads a missing route or a non-admin as no migrations, and rethrows the rest', async () => {
    vi.spyOn(api, 'get').mockRejectedValueOnce({ response: { status: 404 } })
      .mockRejectedValueOnce({ response: { status: 403 } })
      .mockResolvedValueOnce({ data: null })
      .mockRejectedValueOnce({ response: { status: 500 } })
    expect(await listMigrations()).toEqual([])
    expect(await listMigrations()).toEqual([])
    expect(await listMigrations()).toEqual([])
    await expect(listMigrations()).rejects.toEqual({ response: { status: 500 } })
  })

  it('gets one mount, with the legacy count on demand', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data: st })
    await getMigration('My Media')
    expect(get).toHaveBeenLastCalledWith('/enc/migration?mount=My+Media')
    await getMigration('My Media', true)
    expect(get).toHaveBeenLastCalledWith('/enc/migration?mount=My+Media&legacy=1')
  })

  it('starts and pauses', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: st })
    await startMigration('M')
    expect(post).toHaveBeenLastCalledWith('/enc/migration', { mount: 'M' })
    await pauseMigration('M')
    expect(post).toHaveBeenLastCalledWith('/enc/migration/pause', { mount: 'M' })
  })
})
