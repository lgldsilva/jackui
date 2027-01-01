import { render } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useBottomBar } from './useBottomBar'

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
