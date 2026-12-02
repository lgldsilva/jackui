import { describe, expect, it, vi } from 'vitest'
import { CHUNK_RELOADED_FLAG, installChunkReloadGuard } from './chunkReload'

type Listener = (event: Event) => void
function setup(storage: Pick<Storage, 'getItem' | 'setItem'> | null = makeStorage()) {
  const reload = vi.fn()
  let listener: Listener | undefined
  const addEventListener = vi.fn((_type: string, fn: Listener) => { listener = fn })
  const removeEventListener = vi.fn()
  const uninstall = installChunkReloadGuard({ reload, storage, addEventListener, removeEventListener })
  return { reload, storage, addEventListener, removeEventListener, uninstall, fire: () => listener?.(new Event('vite:preloadError')) }
}
function makeStorage(initial = new Map<string, string>()) {
  return {
    getItem: (key: string) => initial.get(key) ?? null,
    setItem: (key: string, value: string) => { initial.set(key, value) },
  }
}

describe('installChunkReloadGuard', () => {
  it('reloads once per tab session', () => {
    const setupResult = setup()
    setupResult.fire()
    expect(setupResult.reload).toHaveBeenCalledTimes(1)
    expect(setupResult.storage?.getItem(CHUNK_RELOADED_FLAG)).toBe('1')
    setupResult.fire()
    expect(setupResult.reload).toHaveBeenCalledTimes(1)
  })
  it('does not reload when the flag is already set', () => {
    const storage = makeStorage(new Map([[CHUNK_RELOADED_FLAG, '1']]))
    const result = setup(storage)
    result.fire()
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when storage is unavailable', () => {
    const result = setup(null)
    result.fire()
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when the flag cannot be stored', () => {
    const storage = { ...makeStorage(), setItem: () => { throw new Error('blocked') } }
    const result = setup(storage)
    result.fire()
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when the flag cannot be read', () => {
    const storage = { ...makeStorage(), getItem: () => { throw new Error('blocked') } }
    const result = setup(storage)
    result.fire()
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('unsubscribe removes the listener', () => {
    const result = setup()
    result.uninstall()
    expect(result.removeEventListener).toHaveBeenCalledWith('vite:preloadError', expect.any(Function))
  })
})
