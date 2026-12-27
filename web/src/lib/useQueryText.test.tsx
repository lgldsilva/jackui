import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useQueryText } from './useQueryState'

const router = vi.hoisted(() => ({ search: '', written: [] as string[] }))
vi.mock('react-router-dom', () => ({
  useSearchParams: () => [new URLSearchParams(router.search), (next: string) => { router.written.push(next) }],
}))
afterEach(() => { cleanup(); router.search = ''; router.written = [] })

it('keeps every letter while the URL lags behind', () => {
  const { result, rerender } = renderHook(() => useQueryText('q'))
  act(() => result.current[1]('l'))
  act(() => result.current[1]('lo'))
  router.search = 'q=l'
  rerender()
  expect(result.current[0]).toBe('lo')
  router.search = 'q=lo'
  rerender()
  expect(result.current[0]).toBe('lo')
  expect(router.written).toEqual(['q=l', 'q=lo'])
})

it('follows the URL when something else changes it', () => {
  router.search = 'q=lost'
  const { result, rerender } = renderHook(() => useQueryText('q'))
  expect(result.current[0]).toBe('lost')
  router.search = ''
  rerender()
  expect(result.current[0]).toBe('')
})

it('accepts an external clear after the router coalesces repeated text', () => {
  const { result, rerender } = renderHook(() => useQueryText('q'))
  act(() => {
    result.current[1]('a')
    result.current[1]('')
    result.current[1]('a')
  })
  router.search = 'q=a'
  rerender()
  expect(result.current[0]).toBe('a')
  router.search = ''
  rerender()
  expect(result.current[0]).toBe('')
})
