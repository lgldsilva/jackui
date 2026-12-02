import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'

vi.mock('./App', () => ({ default: () => null }))
vi.mock('./lib/theme', () => ({ bootstrapTheme: vi.fn() }))
vi.mock('./lib/bootRoute', () => ({ bootRouteRestore: vi.fn() }))
vi.mock('./lib/push', () => ({ registerServiceWorker: vi.fn() }))
vi.mock('./lib/unhandledRejection', () => ({ installUnhandledRejectionToast: vi.fn() }))
vi.mock('./components/Toast', () => ({ notify: vi.fn() }))
vi.mock('./components/ErrorBoundary', () => ({ default: ({ children }: { children: ReactNode }) => children }))
vi.mock('./lib/i18n', () => ({
  default: { t: (key: string) => key },
  i18nReady: { finally: (fn: () => void) => { fn(); return Promise.resolve() } },
}))
vi.mock('react-dom/client', () => {
  const createRoot = vi.fn(() => ({ render: vi.fn() }))
  return { default: { createRoot }, createRoot }
})
vi.mock('react-router-dom', () => ({ BrowserRouter: ({ children }: { children: ReactNode }) => children }))
vi.mock('./lib/chunkReload', async (orig) => ({
  ...(await orig<typeof import('./lib/chunkReload')>()),
  installChunkReloadGuard: vi.fn(),
}))

import { bootstrapTheme } from './lib/theme'
import { registerServiceWorker } from './lib/push'
import { installChunkReloadGuard } from './lib/chunkReload'

afterEach(() => vi.clearAllMocks())

describe('main entry wiring', () => {
  it('installs the chunk guard and bootstraps the app', async () => {
    await import('./main')
    expect(installChunkReloadGuard).toHaveBeenCalledTimes(1)
    const config = vi.mocked(installChunkReloadGuard).mock.calls[0][0]
    expect(config.storage).toBe(window.sessionStorage)
    expect(config.reload).toEqual(expect.any(Function))
    expect(config.addEventListener).toEqual(expect.any(Function))
    expect(config.removeEventListener).toEqual(expect.any(Function))
    expect(bootstrapTheme).toHaveBeenCalledTimes(1)
    expect(registerServiceWorker).toHaveBeenCalledTimes(1)
  })
})
