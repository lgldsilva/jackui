export const CHUNK_RELOADED_FLAG = 'jackui.chunkReloaded'

type Dependencies = {
  reload: () => void
  storage: Pick<Storage, 'getItem' | 'setItem'> | null
  addEventListener: (type: string, fn: (event: Event) => void) => void
  removeEventListener: (type: string, fn: (event: Event) => void) => void
}

export function getSafeSessionStorage(): Storage | null {
  try {
    return window.sessionStorage
  } catch {
    return null
  }
}

export function installChunkReloadGuard(deps: Dependencies): () => void {
  const listener = (_event: Event) => {
    try {
      if (!deps.storage || deps.storage.getItem(CHUNK_RELOADED_FLAG)) return
      deps.storage.setItem(CHUNK_RELOADED_FLAG, '1')
      _event.preventDefault()
      deps.reload()
    } catch {
      return
    }
  }
  deps.addEventListener('vite:preloadError', listener)
  return () => deps.removeEventListener('vite:preloadError', listener)
}
