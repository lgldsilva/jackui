import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it } from 'vitest'
import { HomeStatus } from './HomeDesktop'

afterEach(cleanup)

it('links to the downloads only when the account may see them', () => {
  const status = (downloads: boolean) => <MemoryRouter><HomeStatus online downloads={downloads} /></MemoryRouter>
  const { rerender } = render(status(true))
  expect(screen.getByRole('link')).toHaveAttribute('href', '/downloads')
  rerender(status(false))
  expect(screen.queryByRole('link')).toBeNull()
  expect(screen.getByText('Server online')).toBeVisible()
})
