import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'
import { HomeStatus } from './HomeDesktop'

const access = vi.hoisted(() => ({ stream: true }))
vi.mock('../../auth/permissions', () => ({ usePermissions: () => ({ can: (key: string) => key === 'stream' && access.stream }) }))
vi.mock('../RateWidget', () => ({ default: () => <span>Rate</span> }))

afterEach(cleanup)

it('unmounts rates independently of the downloads link when stream access is revoked', () => {
  const status = () => <MemoryRouter><HomeStatus online downloads /></MemoryRouter>
  const { rerender } = render(status())
  expect(screen.getByText('Rate')).toBeVisible()
  access.stream = false
  rerender(status())
  expect(screen.queryByText('Rate')).toBeNull()
  expect(screen.getByRole('link')).toHaveAttribute('href', '/downloads')
})
