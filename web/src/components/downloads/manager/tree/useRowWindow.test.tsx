import { afterEach, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useRowWindow, visibleRange, WHOLE_LIST } from './useRowWindow'

afterEach(() => vi.unstubAllGlobals())

it('renders a short list whole', () => {
  expect(visibleRange(WHOLE_LIST, 9999, 640, 32)).toEqual({ start: 0, end: WHOLE_LIST })
  expect(visibleRange(0, 0, 640, 32)).toEqual({ start: 0, end: 0 })
})

it('always covers what is on screen, and little more, wherever a long list is scrolled', () => {
  const count = 14_000
  for (const row of [32, 44, 56]) for (const view of [96, 640, 1400]) for (let top = 0; top <= count * row - view; top += 9973) {
    const { start, end } = visibleRange(count, top, view, row)
    expect(start * row).toBeLessThanOrEqual(top)
    expect(end * row).toBeGreaterThanOrEqual(Math.min(count * row, top + view))
    expect(end - start).toBeLessThanOrEqual(Math.ceil(view / row) + 36)
  }
})

it('measures the rows, follows the scroll and the resizes, and reveals a row under the header', () => {
  let resized = () => {}
  const disconnect = vi.fn()
  vi.stubGlobal('ResizeObserver', class { constructor(cb: () => void) { resized = cb } observe() {} disconnect = disconnect })
  const box = document.createElement('div')
  box.innerHTML = '<p data-i="0"></p><p role="row"></p>'
  Object.defineProperty(box.lastChild, 'offsetHeight', { value: 40 })
  Object.defineProperty(box.firstChild, 'offsetHeight', { value: 50 })
  let height = 500
  Object.defineProperty(box, 'clientHeight', { get: () => height })
  const { result, rerender, unmount } = renderHook(({ count }) => {
    const win = useRowWindow(count);
    (win.scroller as { current: HTMLElement }).current = box
    return win
  }, { initialProps: { count: 1000 } })
  expect(result.current).toMatchObject({ start: 0, end: 34, page: 8, before: 0, after: 966 * 50 })

  act(() => result.current.reveal(500))
  expect(box.scrollTop).toBe(501 * 50 - 460)
  expect(result.current.start).toBeLessThanOrEqual(491)
  expect(result.current.before).toBe(result.current.start * 50)
  act(() => result.current.reveal(500)) // already visible: stays
  expect(box.scrollTop).toBe(501 * 50 - 460)
  act(() => result.current.reveal(3))
  expect(box.scrollTop).toBe(150)

  height = 1000
  act(() => resized())
  expect(result.current.page).toBe(18)
  act(() => result.current.reveal(900))
  rerender({ count: 200 }) // the filter left fewer rows than the scroll position
  expect(result.current.end).toBeLessThanOrEqual(200)
  expect(result.current.end).toBeGreaterThan(result.current.start)
  unmount()
  expect(disconnect).toHaveBeenCalled()
})

it('does nothing before it has a scroller', () => {
  const { result } = renderHook(() => useRowWindow(500))
  act(() => { result.current.reveal(400); result.current.onScroll() })
  expect(result.current.start).toBe(0)
})
