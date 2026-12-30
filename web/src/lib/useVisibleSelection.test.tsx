import { act, cleanup, renderHook } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, it } from 'vitest'
import { allListedSelected, useVisibleSelection, visibleSelection } from './useVisibleSelection'

afterEach(cleanup)

it('keeps only what is listed, and the same set when nothing left', () => {
  const picked = new Set(['a', 'b'])
  expect(visibleSelection(picked, ['a', 'b', 'c'])).toBe(picked)
  expect(visibleSelection(picked, ['b', 'c'])).toEqual(new Set(['b']))
  expect(visibleSelection(picked, [])).toEqual(new Set())
})

it('compares items, not counts', () => {
  expect(allListedSelected(new Set(['a', 'b']), ['c', 'd'])).toBe(false)
  expect(allListedSelected(new Set(['a', 'b']), ['b'])).toBe(true)
  expect(allListedSelected(new Set(), [])).toBe(false)
})

it('an item that left the list does not come back selected', () => {
  const { result, rerender } = renderHook(({ listed }) => {
    const [picked, setPicked] = useState(new Set<string>())
    return { setPicked, selected: useVisibleSelection(picked, setPicked, listed) }
  }, { initialProps: { listed: ['a', 'b'] } })
  act(() => result.current.setPicked(new Set(['a', 'b'])))
  rerender({ listed: ['b'] })
  expect(result.current.selected).toEqual(new Set(['b']))
  rerender({ listed: ['a', 'b'] })
  expect(result.current.selected).toEqual(new Set(['b']))
})
