import { afterEach, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { chooseDensity, useHomeDensity } from '../lib/homeDensity'
import ThemeToggle from './ThemeToggle'

function Preview() {
  const density = useHomeDensity()
  return <><ThemeToggle variant="mobile" /><output>{density}</output></>
}

afterEach(() => {
  cleanup()
  chooseDensity('cinematic')
  localStorage.clear()
  document.documentElement.classList.remove('dark')
})

it('applies themes independently of Home density and keeps both through remount', () => {
  render(<Preview />)
  const button = (name: string) => screen.getByRole('button', { name })
  const open = button('Appearance')
  open.focus()
  fireEvent.click(open)
  expect(button('System')).toHaveAttribute('aria-pressed', 'true')
  expect(button('Cinematic')).toHaveAttribute('aria-pressed', 'true')
  fireEvent.click(button('Compact'))
  fireEvent.click(button('Dark'))
  expect(document.documentElement).toHaveClass('dark')
  expect(screen.getByRole('status')).toHaveTextContent('compact')
  expect(localStorage.getItem('jackui:home.density')).toBe('"compact"')
  fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
  expect(screen.queryByRole('dialog')).toBeNull()
  cleanup()
  render(<Preview />)
  fireEvent.click(button('Appearance'))
  expect(button('Dark')).toHaveAttribute('aria-pressed', 'true')
  expect(button('Compact')).toHaveAttribute('aria-pressed', 'true')
  fireEvent.click(button('Minimal'))
  fireEvent.click(button('Light'))
  expect(document.documentElement).not.toHaveClass('dark')
  expect(screen.getByRole('status')).toHaveTextContent('minimal')
})
