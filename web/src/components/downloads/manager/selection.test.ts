import { expect, it } from 'vitest'
import { inverted, rangeBetween, toggled } from './selection'

const ids = ['a', 'b', 'c', 'd']
it('takes the rows between two in either direction, and only the end without a start', () => {
  expect(rangeBetween(ids, 'b', 'd')).toEqual(['b', 'c', 'd'])
  expect(rangeBetween(ids, 'd', 'b')).toEqual(['b', 'c', 'd'])
  expect(rangeBetween(ids, 'c', 'c')).toEqual(['c'])
  expect(rangeBetween(ids, undefined, 'c')).toEqual(['c'])
  expect(rangeBetween(ids, 'filtered out', 'c')).toEqual(['c'])
})
it('toggles and inverts without touching the set it was given', () => {
  const selected = new Set(['a', 'c'])
  expect([...toggled(selected, 'a')]).toEqual(['c'])
  expect([...toggled(selected, 'b')]).toEqual(['a', 'c', 'b'])
  expect([...inverted(ids, selected)]).toEqual(['b', 'd'])
  expect([...selected]).toEqual(['a', 'c'])
})
