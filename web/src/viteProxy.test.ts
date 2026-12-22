// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { loadConfigFromFile } from 'vite'

// The backend compares a mutation's Origin with Host. A dev server opened from
// another device over plain http has nothing else to prove it is the same site,
// so the proxy has to pass Host through untouched.
describe('vite dev proxy', () => {
  it('keeps the Host header of the dev server', async () => {
    const loaded = await loadConfigFromFile({ command: 'serve', mode: 'development' }, 'vite.config.ts')
    const proxy = loaded?.config.server?.proxy ?? {}
    expect(Object.keys(proxy).sort()).toEqual(['/api', '/healthz', '/status'])
    for (const options of Object.values(proxy)) {
      expect(options).toMatchObject({ target: 'http://localhost:8989', changeOrigin: false })
    }
  })
})
