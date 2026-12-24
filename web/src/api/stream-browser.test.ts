import { afterEach, describe, expect, it, vi } from 'vitest'
import { isIOS } from './stream-browser'

const MAC = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)'
const onDevice = (ua: string, touch: number) => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(ua)
  Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: touch })
}
afterEach(() => {
  vi.restoreAllMocks()
  Reflect.deleteProperty(navigator, 'maxTouchPoints')
})

describe('isIOS', () => {
  // Since iPadOS 13 the iPad asks for desktop sites: only the touch screen tells
  // it from a Mac. Home Screen apps drop the "Version/… Safari/…" suffix.
  it.each([
    ['iPhone, Safari', 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15 Version/18.6 Mobile/15E148 Safari/604.1', 5],
    ['iPhone, Home Screen', 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148', 5],
    ['iPad as a Mac, Safari', `${MAC} Version/26.0 Safari/605.1.15`, 5],
    ['iPad as a Mac, Home Screen', MAC, 5],
    ['iPad, mobile site', 'Mozilla/5.0 (iPad; CPU OS 18_6 like Mac OS X) AppleWebKit/605.1.15 Version/18.6 Mobile/15E148 Safari/604.1', 5],
  ])('%s', (_name, ua, touch) => {
    onDevice(ua, touch)
    expect(isIOS()).toBe(true)
  })

  it.each([
    ['Mac, Safari', `${MAC} Version/26.0 Safari/605.1.15`, 0],
    ['Windows touch laptop', 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140 Safari/537.36', 10],
  ])('not on %s', (_name, ua, touch) => {
    onDevice(ua, touch)
    expect(isIOS()).toBe(false)
  })
})
