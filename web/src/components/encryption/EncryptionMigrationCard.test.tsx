import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '../../test-setup'
import type { MigrationStatus } from '../../api/encMigration'

const listMigrations = vi.fn()
const getMigration = vi.fn()
const startMigration = vi.fn()
const pauseMigration = vi.fn()
vi.mock('../../api/encMigration', () => ({
  listMigrations: (...a: unknown[]) => listMigrations(...a),
  getMigration: (...a: unknown[]) => getMigration(...a),
  startMigration: (...a: unknown[]) => startMigration(...a),
  pauseMigration: (...a: unknown[]) => pauseMigration(...a),
}))

import EncryptionMigrationCard, { MIGRATION_POLL_MS } from './EncryptionMigrationCard'

afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks() })

const status = (over: Partial<MigrationStatus>): MigrationStatus => ({
  mount: 'Vault', state: 'idle', filesTotal: 0, filesDone: 0, bytesTotal: 0, bytesDone: 0, ...over,
})

async function renderCard(list: MigrationStatus[]) {
  listMigrations.mockResolvedValue(list)
  const view = render(<EncryptionMigrationCard />)
  await waitFor(() => expect(listMigrations).toHaveBeenCalled())
  return view
}

describe('EncryptionMigrationCard', () => {
  it('renders nothing without encrypted mounts', async () => {
    const { container } = await renderCard([])
    expect(container).toBeEmptyDOMElement()
  })

  it('starts an idle migration and shows its progress', async () => {
    await renderCard([status({})])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    expect(within(row).getByText('Not started')).toBeInTheDocument()
    expect(within(row).queryByRole('progressbar')).toBeNull()
    startMigration.mockResolvedValue(status({ state: 'running', filesTotal: 4, filesDone: 1, bytesTotal: 400, bytesDone: 100, current: 'Movies/a.mkv' }))
    await userEvent.click(within(row).getByRole('button', { name: /start migration/i }))
    expect(startMigration).toHaveBeenCalledWith('Vault')
    expect(await within(row).findByText('Migrating')).toBeInTheDocument()
    expect(within(row).getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
    expect(within(row).getByText(/1 of 4 files/)).toBeInTheDocument()
    expect(within(row).getByText('Now: Movies/a.mkv')).toBeInTheDocument()
    expect(within(row).getByRole('button', { name: /pause/i })).toBeInTheDocument()
  })

  it('pauses a running migration and offers resume', async () => {
    await renderCard([status({ state: 'running', filesTotal: 2, bytesTotal: 10 })])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    pauseMigration.mockResolvedValue(status({ state: 'paused', filesTotal: 2, bytesTotal: 10, bytesDone: 5 }))
    await userEvent.click(within(row).getByRole('button', { name: /pause/i }))
    expect(pauseMigration).toHaveBeenCalledWith('Vault')
    expect(await within(row).findByRole('button', { name: /resume/i })).toBeInTheDocument()
    expect(within(row).getByText('Paused')).toBeInTheDocument()
  })

  it('shows a failure and resumes it', async () => {
    await renderCard([status({ state: 'failed', error: 'a.txt: verification failed' })])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    expect(within(row).getByRole('alert')).toHaveTextContent('verification failed')
    startMigration.mockResolvedValue(status({ state: 'running' }))
    await userEvent.click(within(row).getByRole('button', { name: /resume/i }))
    expect(startMigration).toHaveBeenCalledWith('Vault')
  })

  it('reports an action error without losing the row', async () => {
    await renderCard([status({ state: 'completed', filesDone: 3, filesTotal: 3 })])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    expect(within(row).getByRole('progressbar')).toHaveAttribute('aria-valuenow', '100')
    startMigration.mockRejectedValue({ response: { data: { error: 'migration already running' } } })
    await userEvent.click(within(row).getByRole('button', { name: /run again/i }))
    expect(await screen.findByText('migration already running')).toBeInTheDocument()
    expect(screen.getByRole('listitem', { name: 'Vault' })).toBeInTheDocument()
  })

  it('counts the plaintext files left on demand', async () => {
    await renderCard([status({})])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    getMigration.mockResolvedValue(status({ legacyFiles: 12, legacyBytes: 2048 }))
    await userEvent.click(within(row).getByRole('button', { name: /count plaintext files/i }))
    expect(getMigration).toHaveBeenCalledWith('Vault', true)
    expect(await within(row).findByText('12 plaintext files left (2 KB)')).toBeInTheDocument()
  })

  it('surfaces a failed count', async () => {
    await renderCard([status({})])
    const row = await screen.findByRole('listitem', { name: 'Vault' })
    getMigration.mockRejectedValue(new Error('could not count the plaintext files'))
    await userEvent.click(within(row).getByRole('button', { name: /count plaintext files/i }))
    expect(await screen.findByText('could not count the plaintext files')).toBeInTheDocument()
  })

  it('polls while a migration runs and stops once it is done', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    listMigrations
      .mockResolvedValueOnce([status({ state: 'running', bytesTotal: 100, bytesDone: 10 })])
      .mockResolvedValueOnce([status({ state: 'running', bytesTotal: 100, bytesDone: 60 })])
      .mockResolvedValue([status({ state: 'completed', bytesTotal: 100, bytesDone: 100 })])
    render(<EncryptionMigrationCard />)
    const bar = await screen.findByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '10')
    await act(async () => { await vi.advanceTimersByTimeAsync(MIGRATION_POLL_MS) })
    await waitFor(() => expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '60'))
    await act(async () => { await vi.advanceTimersByTimeAsync(MIGRATION_POLL_MS) })
    await waitFor(() => expect(screen.getByText('Completed')).toBeInTheDocument())
    const calls = listMigrations.mock.calls.length
    await act(async () => { await vi.advanceTimersByTimeAsync(MIGRATION_POLL_MS * 3) })
    expect(listMigrations.mock.calls.length).toBe(calls)
  })

  it('shows a load error', async () => {
    listMigrations.mockRejectedValue(new Error('boom'))
    render(<EncryptionMigrationCard />)
    expect(await screen.findByRole('alert')).toHaveTextContent('boom')
  })
})
