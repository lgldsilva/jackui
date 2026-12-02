import { beforeEach, describe, expect, it, vi } from 'vitest'
import { setRevealHidden } from '../lib/reveal'
import { api, withToken } from './http'

describe('withToken media credentials', () => {
  beforeEach(() => {
    localStorage.clear()
    setRevealHidden(false)
  })

  it('omits revealHidden while the curtain is closed', () => {
    expect(withToken('/api/local/file?mount=M&path=p')).toBe('/api/local/file?mount=M&path=p')
  })

  it('adds revealHidden even when auth is disabled', () => {
    setRevealHidden(true)
    expect(withToken('/api/local/file?mount=M&path=p')).toBe('/api/local/file?mount=M&path=p&revealHidden=1')
  })

  it('replaces stale credentials without duplicating other parameters', () => {
    setRevealHidden(true)
    const first = withToken('/api/local/file?mount=M&revealHidden=0&token=old&path=p', 'new')
    const second = withToken(first, 'new')
    expect(second).toBe('/api/local/file?mount=M&path=p&revealHidden=1&token=new')
  })

  it('removes stale revealHidden after the curtain closes', () => {
    expect(withToken('/api/local/file?mount=M&revealHidden=1&path=p')).toBe('/api/local/file?mount=M&path=p')
  })
})


it('preserves a captured closed-curtain header if reveal changes before dispatch', async () => {
  setRevealHidden(false)
  const adapter = vi.fn(async (config: import('axios').InternalAxiosRequestConfig) => ({
    data: [], status: 200, statusText: 'OK', headers: {}, config,
  }))
  const request = api.get('/recommendations', { headers: { 'X-JackUI-Reveal-Hidden': '0' }, adapter })
  setRevealHidden(true)
  await request
  expect(adapter.mock.calls[0][0].headers.get('X-JackUI-Reveal-Hidden')).toBe('0')
  setRevealHidden(false)
})
