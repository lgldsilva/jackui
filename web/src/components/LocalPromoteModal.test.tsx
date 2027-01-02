import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ComponentProps } from 'react'
import LocalPromoteModal from './LocalPromoteModal'

const m = vi.hoisted(() => ({ preview: vi.fn() }))
vi.mock('../api/client', async importOriginal => ({
  ...(await importOriginal<object>()),
  localPromotePreview: m.preview,
  fetchPromoteDestinations: () => Promise.resolve([]),
  downloadPromoteBrowse: () => Promise.resolve({ dirs: [] }),
}))
vi.mock('../lib/transfers', async importOriginal => ({
  ...(await importOriginal<object>()),
  useTrackedJobs: () => ({ start: vi.fn(), jobs: [], bump: vi.fn() }) }))

type Entries = ComponentProps<typeof LocalPromoteModal>['entries']
const file = (name: string) => [{ name, path: name, isDir: false, size: 1 }] as unknown as Entries
const modal = (entries: Entries) => <LocalPromoteModal mount="M" entries={entries} onClose={vi.fn()} onPromoted={vi.fn()} />

describe('LocalPromoteModal', () => {
  beforeEach(() => { m.preview.mockReset().mockResolvedValue({ previews: [] }) })

  afterEach(cleanup)

  // The preview sends the name of the file to the AI.
  it.each([['after closing', true], ['straight from one to the other', false]])('asks the AI again for each batch, %s', async (_, closes) => {
    const { rerender } = render(modal(file('a.mkv')))
    fireEvent.click(screen.getByRole('checkbox'))
    await waitFor(() => expect(m.preview).toHaveBeenCalledTimes(1))
    if (closes) rerender(modal([]))
    rerender(modal(file('b.mkv')))
    expect(await screen.findByRole('checkbox')).not.toBeChecked()
    expect(m.preview).toHaveBeenCalledTimes(1)
  })
})
