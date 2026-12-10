import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { SharedWithMeList } from './SharedWithMeList'
import type { SharedWithMeItem } from '../../api/shares'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, opts?: Record<string, unknown>) => (opts ? `${k}:${JSON.stringify(opts)}` : k) }),
}))

const listSharedWithMe = vi.fn()
vi.mock('../../api/shares', () => ({ listSharedWithMe: () => listSharedWithMe() }))

afterEach(() => { cleanup(); vi.resetAllMocks() })

const item = (over: Partial<SharedWithMeItem>): SharedWithMeItem => ({
  id: 's1', mount: 'M', path: 'Movies/Heat (1995)', itemKind: 'dir', canWrite: false,
  ownerUsername: 'alice', stale: false, createdAt: '', ...over,
})

describe('SharedWithMeList', () => {
  it('renders nothing when there are no shares or the call fails', async () => {
    listSharedWithMe.mockRejectedValue(new Error('404'))
    const { container } = render(<SharedWithMeList onOpen={vi.fn()} />)
    await waitFor(() => expect(listSharedWithMe).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
  })

  it('lists shares with owner and rights, and opens one on click', async () => {
    const heat = item({})
    const notes = item({ id: 's2', path: 'notes.md', itemKind: 'file', canWrite: true, ownerUsername: 'dave' })
    listSharedWithMe.mockResolvedValue([heat, notes])
    const onOpen = vi.fn()
    const onOpened = vi.fn()
    render(<SharedWithMeList onOpen={onOpen} onOpened={onOpened} activeShareId="s2" />)

    expect(await screen.findByText('Heat (1995)')).toBeInTheDocument()
    expect(screen.getByText('local.share.sharedWithMe')).toBeInTheDocument()
    expect(screen.getByText(/local\.share\.byOwner:\{"user":"alice"\} · local\.share\.readOnly/)).toBeInTheDocument()
    expect(screen.getByText(/local\.share\.byOwner:\{"user":"dave"\} · local\.share\.canEdit/)).toBeInTheDocument()
    expect(screen.getByText('notes.md').closest('button')?.className).toContain('text-green-400')

    fireEvent.click(screen.getByText('Heat (1995)'))
    expect(onOpen).toHaveBeenCalledWith(heat)
    expect(onOpened).toHaveBeenCalled()
  })

  it('disables stale shares with a tooltip', async () => {
    listSharedWithMe.mockResolvedValue([item({ stale: true })])
    const onOpen = vi.fn()
    render(<SharedWithMeList onOpen={onOpen} />)
    const btn = (await screen.findByText('Heat (1995)')).closest('button') as HTMLButtonElement
    expect(btn).toBeDisabled()
    expect(btn).toHaveAttribute('title', 'local.share.staleTooltip')
    fireEvent.click(btn)
    expect(onOpen).not.toHaveBeenCalled()
  })
})
