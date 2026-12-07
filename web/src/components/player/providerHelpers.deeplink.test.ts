import { beforeEach, describe, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ libraryList: vi.fn(), revealed: false }))
vi.mock('../../api/client', () => ({ libraryList: m.libraryList }))
vi.mock('../../lib/reveal', () => ({ isRevealHidden: () => m.revealed }))

import { resolveDeepLinkPlay } from './providerHelpers'

const H = 'd'.repeat(40)
const hint = { magnet: `magnet:?xt=urn:btih:${H}&tr=udp://t:1`, name: 'Hinted', kind: 'video' as const }
const flush = () => new Promise(r => setTimeout(r, 0))

describe('resolveDeepLinkPlay carries the deep-link hint', () => {
  beforeEach(() => { m.libraryList.mockReset(); m.revealed = false })

  it('curtain closed: not in either list → plays with the hint', async () => {
    m.libraryList.mockResolvedValue([])
    const play = vi.fn()
    resolveDeepLinkPlay(H, 1, 30, play, hint)
    await flush()
    expect(play).toHaveBeenCalledOnce()
    const [r, f, t] = play.mock.calls[0]
    expect(r.magnetUri).toBe(hint.magnet)
    expect(r.title).toBe('Hinted')
    expect([f, t]).toEqual([1, 30])
  })

  it('curtain closed: an item only behind the curtain is not auto-played', async () => {
    m.libraryList.mockImplementation(async (o: { revealHidden?: boolean }) => (o.revealHidden ? [{ infoHash: H, name: 'secret' }] : []))
    const play = vi.fn()
    resolveDeepLinkPlay(H, undefined, undefined, play, hint)
    await flush()
    expect(play).not.toHaveBeenCalled()
  })

  it('curtain open: library failure still plays with the hint', async () => {
    m.revealed = true
    m.libraryList.mockRejectedValue(new Error('offline'))
    const play = vi.fn()
    resolveDeepLinkPlay(H, undefined, undefined, play, hint)
    await flush()
    expect(play.mock.calls[0][0].magnetUri).toBe(hint.magnet)
  })

  it('a throwing play callback does not leave an unhandled rejection', async () => {
    m.libraryList.mockResolvedValue([])
    const play = vi.fn(() => { throw new Error('boom') })
    resolveDeepLinkPlay(H, undefined, undefined, play, hint)
    await flush()
    expect(play).toHaveBeenCalledOnce()
  })
})
