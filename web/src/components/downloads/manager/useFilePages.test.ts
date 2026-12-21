import { act, renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import { useFilePages } from './useFilePages'

// Pagination contract: page starts at 1,
// size starts at 50 (options 25/50/100), resetKey restarts pagination and a
// shrinking total clamps the current page.

it('starts on page 1 with size 50 and offset 0', () => {
  const { result } = renderHook(() => useFilePages(1000, 'parent-a'))
  expect(result.current.page).toBe(1)
  expect(result.current.pageSize).toBe(50)
  expect(result.current.offset).toBe(0)
})

it('computes the offset for the current page', () => {
  const { result } = renderHook(() => useFilePages(1000, 'k'))
  act(() => result.current.onPage(3))
  expect(result.current.page).toBe(3)
  expect(result.current.offset).toBe(100)
})

it('clamps onPage below 1 and past the last page', () => {
  const { result } = renderHook(() => useFilePages(120, 'k')) // 3 pages @ 50
  act(() => result.current.onPage(0))
  expect(result.current.page).toBe(1)
  act(() => result.current.onPage(99))
  expect(result.current.page).toBe(3)
})

it('resets to page 1 when the size changes and keeps it when the parent key changes', () => {
  const { result, rerender } = renderHook(({ total, key }: { total: number; key: string }) => useFilePages(total, key), {
    initialProps: { total: 1000, key: 'parent-a' },
  })
  act(() => result.current.onPage(4))
  act(() => result.current.onSize(100))
  expect(result.current.pageSize).toBe(100)
  expect(result.current.page).toBe(1)

  rerender({ total: 1000, key: 'parent-b' })
  expect(result.current.page).toBe(1)
  expect(result.current.pageSize).toBe(100)
})

it('clamps the page when the total shrinks and the clamp persists on growth', () => {
  const { result, rerender } = renderHook(({ total }: { total: number }) => useFilePages(total, 'k'), {
    initialProps: { total: 1000 },
  })
  act(() => result.current.onPage(20))
  rerender({ total: 250 }) // 20×50 was past the new last page (5)
  expect(result.current.page).toBe(5)
  expect(result.current.pageSize).toBe(50)
  // The derived offset is already correct on the render that shrank the total:
  expect(result.current.offset).toBe(200)
  // Growing the total back must NOT resurrect the old page 20:
  rerender({ total: 1000 })
  expect(result.current.page).toBe(5)
  expect(result.current.offset).toBe(200)
})

it('never leaves the range when the total hits zero', () => {
  const { result, rerender } = renderHook(({ total }: { total: number }) => useFilePages(total, 'k'), {
    initialProps: { total: 80 },
  })
  act(() => result.current.onPage(2))
  rerender({ total: 0 })
  expect(result.current.page).toBe(1)
  expect(result.current.offset).toBe(0)
})

it('exposes page 1 and offset 0 synchronously on the first render after a key change', () => {
  const { result, rerender } = renderHook(({ total, key }: { total: number; key: string }) => useFilePages(total, key), {
    initialProps: { total: 1000, key: 'parent-a' },
  })
  act(() => result.current.onPage(7))
  rerender({ total: 1000, key: 'parent-b' })
  // No stale offset reaches the Drive fetch on the reset render itself:
  expect(result.current.page).toBe(1)
  expect(result.current.offset).toBe(0)
  expect(result.current.pageSize).toBe(50)
})
