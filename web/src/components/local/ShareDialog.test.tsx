import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react'
import { ShareDialog } from './ShareDialog'
import type { LocalEntry } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, opts?: Record<string, unknown>) => (opts ? `${k}:${JSON.stringify(opts)}` : k) }),
}))

const listItemShares = vi.fn()
const listShareRecipients = vi.fn()
const createShare = vi.fn()
const revokeShare = vi.fn()
vi.mock('../../api/shares', async (orig) => ({
  ...(await orig<typeof import('../../api/shares')>()),
  listItemShares: (...a: unknown[]) => listItemShares(...a),
  listShareRecipients: (...a: unknown[]) => listShareRecipients(...a),
  createShare: (...a: unknown[]) => createShare(...a),
  revokeShare: (...a: unknown[]) => revokeShare(...a),
}))

afterEach(() => { cleanup(); vi.resetAllMocks() })

const entry: LocalEntry = { name: 'Heat (1995)', path: 'Movies/Heat (1995)', isDir: true, size: 0, modTime: '', isPlayable: false }
const grant = (id: string, user: string, canWrite = false) => ({
  id, mount: 'M', path: entry.path, itemKind: 'dir', recipientUserId: 1, recipientUsername: user, canWrite, createdAt: '',
})
const httpErr = (error: string) => ({ response: { data: { error } } })

function setup(grants = [grant('g1', 'bob', true)], recipients = [{ id: 7, username: 'carol' }]) {
  listItemShares.mockResolvedValue(grants)
  listShareRecipients.mockResolvedValue(recipients)
  const onClose = vi.fn()
  render(<ShareDialog mount="M" entry={entry} onClose={onClose} />)
  return { onClose }
}

describe('ShareDialog', () => {
  it('renders nothing without an entry', () => {
    const { container } = render(<ShareDialog mount="M" entry={null} onClose={vi.fn()} />)
    expect(container).toBeEmptyDOMElement()
    expect(listItemShares).not.toHaveBeenCalled()
  })

  it('loads the current grants and recipients', async () => {
    setup()
    expect(await screen.findByText('bob')).toBeInTheDocument()
    expect(screen.getByText('local.share.canEdit')).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'carol' })).toBeInTheDocument()
    expect(listItemShares).toHaveBeenCalledWith('M', 'Movies/Heat (1995)')
    expect(listShareRecipients).toHaveBeenCalledWith('M')
  })

  it('shows the empty states', async () => {
    setup([], [])
    expect(await screen.findByText('local.share.noGrants')).toBeInTheDocument()
    expect(screen.getByText('local.share.noRecipients')).toBeInTheDocument()
  })

  it('adds a share with edit rights', async () => {
    setup([])
    createShare.mockResolvedValue(grant('g2', 'carol', true))
    fireEvent.change(await screen.findByLabelText('local.share.recipient'), { target: { value: '7' } })
    fireEvent.click(screen.getByLabelText('local.share.allowEdit'))
    fireEvent.click(screen.getByRole('button', { name: 'local.share.add' }))
    await waitFor(() => expect(createShare).toHaveBeenCalledWith({ mount: 'M', path: entry.path, recipientUserId: 7, canWrite: true }))
    expect(await screen.findByLabelText('local.share.revokeFor:{"user":"carol"}')).toBeInTheDocument()
  })

  it('ignores submit without a recipient', async () => {
    setup([])
    const btn = await screen.findByRole('button', { name: 'local.share.add' })
    expect(btn).toBeDisabled()
    fireEvent.submit(btn.closest('form') as HTMLFormElement)
    expect(createShare).not.toHaveBeenCalled()
  })

  it.each([
    ['share_target_not_encrypted', 'local.share.errors.notEncrypted'],
    ['share_target_not_per_user', 'local.share.errors.notPerUser'],
    ['share_target_missing', 'local.share.errors.missing'],
    ['share_recipient_not_allowed', 'local.share.errors.recipientNotAllowed'],
    ['share_owner_only', 'local.share.errors.ownerOnly'],
  ])('translates the %s error', async (code, key) => {
    setup([])
    createShare.mockRejectedValue(httpErr(code))
    fireEvent.change(await screen.findByLabelText('local.share.recipient'), { target: { value: '7' } })
    fireEvent.click(screen.getByRole('button', { name: 'local.share.add' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(key)
  })

  it('falls back to the backend message for other errors', async () => {
    listItemShares.mockRejectedValue(httpErr('database down'))
    listShareRecipients.mockResolvedValue([])
    render(<ShareDialog mount="M" entry={entry} onClose={vi.fn()} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('database down')
  })

  it('revokes a grant', async () => {
    setup()
    revokeShare.mockResolvedValue(undefined)
    fireEvent.click(await screen.findByLabelText('local.share.revokeFor:{"user":"bob"}'))
    await waitFor(() => expect(revokeShare).toHaveBeenCalledWith('g1'))
    expect(await screen.findByText('local.share.noGrants')).toBeInTheDocument()
  })

  it('keeps the grant and shows the error when revoke fails', async () => {
    setup()
    revokeShare.mockRejectedValue(httpErr('share_owner_only'))
    fireEvent.click(await screen.findByLabelText('local.share.revokeFor:{"user":"bob"}'))
    expect(await screen.findByRole('alert')).toHaveTextContent('local.share.errors.ownerOnly')
    expect(screen.getByText('bob')).toBeInTheDocument()
  })

  it('closes', async () => {
    const { onClose } = setup()
    await screen.findByText('bob')
    const closeButtons = screen.getAllByRole('button', { name: 'local.close' })
    fireEvent.click(closeButtons[closeButtons.length - 1])
    expect(onClose).toHaveBeenCalled()
  })
})
