import { describe, it, expect, vi, beforeEach } from 'vitest'
import { popOutHref, popOutToNewTab } from './popOut'
import type { SearchResult } from '../../api/client'

const H = 'c'.repeat(40)
const result = { title: 'Movie', magnetUri: `magnet:?xt=urn:btih:${H}&tr=udp://t:1`, infoHash: H } as SearchResult

describe('popOut', () => {
  beforeEach(() => { vi.stubGlobal('open', vi.fn()) })

  it('keeps file and current position', () => {
    const media = { currentTime: 93.7, pause: vi.fn() } as unknown as HTMLMediaElement
    const p = new URLSearchParams(popOutHref({ hash: H, result, fileIndex: 2, media }).slice(2))
    expect(p.get('play')).toBe(H)
    expect(p.get('f')).toBe('2')
    expect(p.get('t')).toBe('93')
    expect(p.get('m')).toBe(result.magnetUri)
  })

  it('pauses the local media before opening the tab', () => {
    const media = { currentTime: 0, pause: vi.fn() } as unknown as HTMLMediaElement
    popOutToNewTab({ hash: H, result, fileIndex: -1, media })
    expect(media.pause).toHaveBeenCalled()
    expect(globalThis.open).toHaveBeenCalledWith(expect.stringContaining(`play=${H}`), '_blank', 'noopener')
  })
})
