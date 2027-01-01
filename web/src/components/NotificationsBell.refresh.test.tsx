import { act, render, screen } from '@testing-library/react'
import { MemoryRouter, useNavigate, type NavigateFunction } from 'react-router-dom'
import { expect, it, vi } from 'vitest'

const list = vi.hoisted(() => vi.fn())
vi.mock('../api/client', async orig => ({ ...(await orig<typeof import('../api/client')>()), notificationsList: list }))
import NotificationsBell from './NotificationsBell'

let navigate: NavigateFunction = () => {}
function Probe() { navigate = useNavigate(); return null }

it('looks for news when the screen changes, but not on every quick change', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(1_000_000)
  list.mockResolvedValue({ items: [], unread: 0 })
  await act(async () => { render(<MemoryRouter><NotificationsBell /><Probe /></MemoryRouter>) })
  await act(async () => { navigate('/library') })
  expect(list).toHaveBeenCalledTimes(1)

  now.mockReturnValue(1_060_000)
  list.mockResolvedValue({ items: [], unread: 7 })
  await act(async () => { navigate('/downloads') })
  expect(list).toHaveBeenCalledTimes(2)
  expect(screen.getByText('7')).toBeInTheDocument()
  now.mockRestore()
})
