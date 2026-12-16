import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { HomeTransferSlot, TransferPlacement } from './TransferPlacement'

const cancel = vi.hoisted(() => vi.fn())
vi.mock('../lib/transfers', () => ({
  useTransfers: () => ({ cancel, transfers: [{ id: 'one', label: 'Video', kind: 'local-move', status: 'running' }] }),
}))

afterEach(cleanup)

it('keeps one usable transfer panel when desktop Home mounts and unmounts', () => {
  const { rerender, container } = render(<TransferPlacement><HomeTransferSlot /></TransferPlacement>)
  expect(container.querySelectorAll('[data-transfer-dock]')).toHaveLength(1)
  const toggle = container.querySelector<HTMLButtonElement>('.home-transfers button')!
  fireEvent.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  fireEvent.click(toggle)
  fireEvent.click(screen.getByTitle('Cancel'))
  expect(cancel).toHaveBeenCalledWith('one')
  rerender(<TransferPlacement><div /></TransferPlacement>)
  expect(container.querySelectorAll('[data-transfer-dock]')).toHaveLength(1)
  expect(container.querySelector('[data-transfer-dock]')).toHaveClass('fixed')
})
