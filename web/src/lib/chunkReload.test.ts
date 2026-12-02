import { describe, expect, it, vi } from 'vitest'
import { CHUNK_RELOADED_FLAG, getSafeSessionStorage, installChunkReloadGuard } from './chunkReload'

type Listener = (event: Event) => void
function setup(storage: Pick<Storage, 'getItem' | 'setItem'> | null = makeStorage()) {
  const reload = vi.fn()
  let listener: Listener | undefined
  const addEventListener = vi.fn((_type: string, fn: Listener) => { listener = fn })
  const removeEventListener = vi.fn()
  const uninstall = installChunkReloadGuard({ reload, storage, addEventListener, removeEventListener })
  return { reload, storage, addEventListener, removeEventListener, uninstall, fire: (event: Event) => listener?.(event) }
}
function makeStorage(initial = new Map<string, string>()) {
  return {
    getItem: (key: string) => initial.get(key) ?? null,
    setItem: (key: string, value: string) => { initial.set(key, value) },
  }
}
function makeEvent() {
  return {
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true },
  } as Event & { defaultPrevented: boolean }
}

describe('getSafeSessionStorage', () => {
  it('returns the sessionStorage when available', () => {
    expect(getSafeSessionStorage()).toBe(window.sessionStorage)
  })
  it('returns null when the storage is denied', () => {
    const storage = vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(() => { throw new Error('denied') })
    try {
      expect(getSafeSessionStorage()).toBeNull()
    } finally {
      storage.mockRestore()
    }
  })
})

describe('installChunkReloadGuard', () => {
  it('reloads once per tab session', () => {
    const result = setup()
    const event = makeEvent()
    result.fire(event)
    expect(result.addEventListener).toHaveBeenCalledWith('vite:preloadError', expect.any(Function))
    expect(event.defaultPrevented).toBe(true)
    expect(result.reload).toHaveBeenCalledTimes(1)
    expect(result.storage?.getItem(CHUNK_RELOADED_FLAG)).toBe('1')
    result.fire(makeEvent())
    expect(result.reload).toHaveBeenCalledTimes(1)
  })
  it('does not reload when the flag is already set', () => {
    const storage = makeStorage(new Map([[CHUNK_RELOADED_FLAG, '1']]))
    const result = setup(storage)
    const event = makeEvent()
    result.fire(event)
    expect(event.defaultPrevented).toBe(false)
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when storage is unavailable', () => {
    const result = setup(null)
    const event = makeEvent()
    result.fire(event)
    expect(event.defaultPrevented).toBe(false)
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when the flag cannot be stored', () => {
    const storage = { ...makeStorage(), setItem: () => { throw new Error('blocked') } }
    const result = setup(storage)
    const event = makeEvent()
    result.fire(event)
    expect(event.defaultPrevented).toBe(false)
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('does not reload when the flag cannot be read', () => {
    const storage = { ...makeStorage(), getItem: () => { throw new Error('blocked') } }
    const result = setup(storage)
    const event = makeEvent()
    result.fire(event)
    expect(event.defaultPrevented).toBe(false)
    expect(result.reload).not.toHaveBeenCalled()
  })
  it('unsubscribe removes the listener', () => {
    const result = setup()
    const listener = result.addEventListener.mock.calls[0][1]
    result.uninstall()
    expect(result.removeEventListener).toHaveBeenCalledWith('vite:preloadError', listener)
  })
})
