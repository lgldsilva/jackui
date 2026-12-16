import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { HomeRail } from './HomeRail'

afterEach(cleanup)

it('pages overflowing shelves in both directions and stops at the edges', () => {
  const { container, rerender } = render(<HomeRail title="Films">A</HomeRail>)
  const track = container.querySelector<HTMLElement>('.home-track')!
  expect(screen.queryByRole('button')).toBeNull()
  Object.defineProperties(track, { clientWidth: { value: 500 }, scrollWidth: { value: 1000 } })
  track.scrollBy = vi.fn()
  fireEvent.scroll(track)
  const next = screen.getByRole('button', { name: 'Next in Films' })
  const prev = screen.getByRole('button', { name: 'Previous in Films' })
  expect(prev).toBeDisabled()
  fireEvent.click(next)
  expect(track.scrollBy).toHaveBeenCalledWith({ left: 500, behavior: 'auto' })
  track.scrollLeft = 500
  fireEvent.scroll(track)
  expect(next).toBeDisabled()
  fireEvent.click(prev)
  expect(track.scrollBy).toHaveBeenLastCalledWith({ left: -500, behavior: 'auto' })
  rerender(<HomeRail title="Films" empty>A</HomeRail>)
  expect(container).toBeEmptyDOMElement()
})
