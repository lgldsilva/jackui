import { render } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useRef } from 'react'
import { useBottomBar, useMiniPlayerRoom } from './useBottomBar'

function Bar({ gap }: { readonly gap?: number }) { return <div ref={useBottomBar<HTMLDivElement>(gap)} /> }
const reserved = () => document.documentElement.style.getPropertyValue('--bottom-bar-h')

it('reserves room for the bar, and only while it is there', () => {
  const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(70)
  const { unmount } = render(<Bar gap={16} />)
  expect(reserved()).toBe('86px')
  unmount()
  expect(reserved()).toBe('0px')
  height.mockRestore()
})

function Mini({ on }: { readonly on: boolean }) {
  const ref = useRef<HTMLDivElement>(null)
  useMiniPlayerRoom(ref, on)
  return <div ref={ref} />
}

it.each([[1000, '60px'], [300, '0px']])('a minimized player %i px wide asks the screen for %s', (width, room) => {
  const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(60)
  const wide = vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(width)
  const asked = () => document.documentElement.style.getPropertyValue('--mini-player-h')
  const { rerender } = render(<Mini on />)
  expect(asked()).toBe(room)
  rerender(<Mini on={false} />)
  expect(asked()).toBe('0px')
  height.mockRestore(); wide.mockRestore()
})
