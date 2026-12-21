import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import i18n from '../../../lib/i18n'
import { FilePager } from './FilePager'

afterEach(() => { cleanup() })

const t = (key: string, opts?: Record<string, unknown>) => i18n.t(key, opts ?? {})

function pager(total = 260, page = 2, overrides: Partial<Parameters<typeof FilePager>[0]> = {}) {
  const onPage = vi.fn()
  const onSize = vi.fn()
  render(<FilePager total={total} page={page} pageSize={50} onPage={onPage} onSize={onSize} {...overrides}/>)
  return { onPage, onSize }
}

it('renders one compact nav with localized aria-labels and edge buttons', () => {
  pager()
  const nav = screen.getByRole('navigation', { name: t('manager.pagerNav') })
  expect(nav.className).toContain('dm-file-pager')
  expect(screen.getByRole('button', { name: t('manager.pagerFirst') })).toBeVisible()
  expect(screen.getByRole('button', { name: t('manager.pagerPrev') })).toBeVisible()
  expect(screen.getByRole('button', { name: t('manager.pagerNext') })).toBeVisible()
  expect(screen.getByRole('button', { name: t('manager.pagerLast') })).toBeVisible()
})

it('disables the edges on the first and last page and navigates in between', () => {
  const { onPage } = pager(260, 1)
  expect(screen.getByRole('button', { name: t('manager.pagerFirst') })).toBeDisabled()
  expect(screen.getByRole('button', { name: t('manager.pagerPrev') })).toBeDisabled()
  expect(screen.getByRole('button', { name: t('manager.pagerNext') })).toBeEnabled()
  fireEvent.click(screen.getByRole('button', { name: t('manager.pagerNext') }))
  expect(onPage).toHaveBeenCalledWith(2)

  cleanup()
  pager(260, 6) // 6 pages @ 50
  expect(screen.getByRole('button', { name: t('manager.pagerLast') })).toBeDisabled()
  expect(screen.getByRole('button', { name: t('manager.pagerNext') })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: t('manager.pagerFirst') }))
})

it('marks the current page with aria-current and offers clickable neighbors', () => {
  const { onPage } = pager(600, 3) // 12 pages @ 50
  const current = screen.getByRole('button', { name: t('manager.pagerPage', { page: 3 }) })
  expect(current).toHaveAttribute('aria-current', 'page')
  fireEvent.click(current)
  expect(onPage).not.toHaveBeenCalled() // the active page stays inert
  fireEvent.click(screen.getByRole('button', { name: t('manager.pagerPage', { page: 4 }) }))
  expect(onPage).toHaveBeenCalledWith(4)
})

it('shows the page-of status and the range/total indicator', () => {
  pager(260, 2)
  expect(screen.getByText(t('manager.pagerPageOf', { page: 2, total: 6 }))).toBeVisible()
  expect(screen.getByText(t('manager.pagerRange', { start: 51, end: 100, total: 260 }))).toBeVisible()
})

it('jumps via Enter and rejects invalid pages without navigating', () => {
  const { onPage } = pager(260, 2)
  const input = screen.getByRole('spinbutton', { name: t('manager.pagerGoTo') }) as HTMLInputElement

  fireEvent.change(input, { target: { value: '5' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(onPage).toHaveBeenCalledWith(5)

  cleanup()
  const again = pager(260, 2)
  const field = screen.getByRole('spinbutton', { name: t('manager.pagerGoTo') }) as HTMLInputElement
  fireEvent.change(field, { target: { value: '999' } })
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(again.onPage).not.toHaveBeenCalled()
  expect(field.value).toBe('2')

  fireEvent.change(field, { target: { value: 'abc' } })
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(again.onPage).not.toHaveBeenCalled()
})

it('Escape cancels the typed jump and blur only restores the field', () => {
  const { onPage } = pager(260, 2)
  const input = screen.getByRole('spinbutton', { name: t('manager.pagerGoTo') }) as HTMLInputElement
  fireEvent.change(input, { target: { value: '4' } })
  fireEvent.keyDown(input, { key: 'Escape' })
  expect(input.value).toBe('2')
  fireEvent.change(input, { target: { value: '3' } })
  fireEvent.blur(input)
  expect(onPage).not.toHaveBeenCalled() // Enter is the only confirmation
  expect(input.value).toBe('2')
})

it('changes the page size through the localized select', () => {
  const { onSize } = pager(260, 2)
  const select = screen.getByRole('combobox', { name: t('manager.pagerSize') }) as HTMLSelectElement
  fireEvent.change(select, { target: { value: '100' } })
  expect(onSize).toHaveBeenCalledWith(100)
  // Only the shared 25/50/100 options.
  expect([...select.options].map(o => o.value)).toEqual(['25', '50', '100'])
})

it('stays visible on a single page above 25 so the size can switch back', () => {
  const { container } = render(<FilePager total={60} page={1} pageSize={100} onPage={vi.fn()} onSize={vi.fn()}/>)
  expect(container.querySelector('.dm-file-pager')).not.toBeNull()
  // Single page: every edge disabled, but total and the size select remain.
  expect(screen.getByRole('button', { name: t('manager.pagerNext') })).toBeDisabled()
  expect(screen.getByRole('combobox', { name: t('manager.pagerSize') })).toBeEnabled()
  cleanup()
  expect(render(<FilePager total={25} page={1} pageSize={50} onPage={vi.fn()} onSize={vi.fn()}/>)
    .container.querySelector('.dm-file-pager')).toBeNull()
  cleanup()
  expect(render(<FilePager total={26} page={1} pageSize={50} onPage={vi.fn()} onSize={vi.fn()}/>)
    .container.querySelector('.dm-file-pager')).not.toBeNull()
  expect(document.querySelector('.dm-pager')).toBeNull() // old class never comes back
})

it('defends against an out-of-range page prop', () => {
  pager(260, 99)
  expect(screen.getByText(t('manager.pagerPageOf', { page: 6, total: 6 }))).toBeVisible()
})

it('is keyboard reachable: every control is a real button/spinbox/combobox', () => {
  pager(260, 2)
  const nav = screen.getByRole('navigation', { name: t('manager.pagerNav') })
  const focusables = nav.querySelectorAll('button, input, select')
  expect(focusables.length).toBeGreaterThan(5)
  focusables.forEach((el: Element) => { expect(el.tagName === 'BUTTON' || el.tagName === 'INPUT' || el.tagName === 'SELECT').toBe(true) })
})
