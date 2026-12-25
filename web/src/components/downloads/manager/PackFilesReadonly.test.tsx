import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../../lib/i18n'
import * as pubApi from '../../../api/publication'
import { PackFilesReadonly } from './PackFilesReadonly'

const mocks = vi.hoisted(() => ({ canExport: true, save: vi.fn() }))
vi.mock('../../../api/publication', () => ({ listPackPublications: vi.fn() }))
vi.mock('../../../auth/useCanExport', () => ({ useCanExport: () => mocks.canExport }))
vi.mock('../../../lib/saveToDevice', async original => ({ ...await original<object>(), saveToDevice: mocks.save }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))

const hash = 'c'.repeat(40)
// total is the REAL count the pack summary already carries: the pager drives
// off it, one bounded page per request, no +1 probe.
const pack = { infoHash: hash, accountId: 'acc', logicalId: 'log', total: 140 }
const name = 'Big Pack [cccccccc]'

function members(offset: number, limit: number, total = 140): pubApi.Publication[] {
  return Array.from({ length: Math.max(0, Math.min(limit, total - offset)) }, (_, i) => ({
    id: `m${offset + i}`, state: 'remote_verified', accountId: 'acc', logicalId: 'log',
    assetId: `swarm:${hash}:${offset + i}`, contentSize: 10, name: `file${offset + i}.jpg`,
    sourceMode: 'swarm', createdAt: '', updatedAt: '',
  }) as pubApi.Publication)
}

const renderRO = (over: Partial<typeof pack> = {}) =>
  render(<PackFilesReadonly pack={{ ...pack, ...over }} name={name} />)

beforeEach(async () => {
  mocks.canExport = true
  await i18n.changeLanguage('pt-BR')
  const api = vi.mocked(pubApi.listPackPublications)
  api.mockReset()
  api.mockImplementation(async (_p: pubApi.PackRef, _f: pubApi.PackFilter, offset: number, limit: number) =>
    members(offset, limit))
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

describe('PackFilesReadonly', () => {
  it('fetches one bounded page (limit = pageSize, no probe) and navigates by the real total', async () => {
    const user = userEvent.setup()
    renderRO()
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(
      { infoHash: hash, accountId: 'acc', logicalId: 'log' }, 'all', 0, 50)
    expect(screen.queryByText('file50.jpg')).toBeNull() // exactly one page
    expect(screen.getByRole('button', { name: 'Próxima página' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Última página' })).toBeEnabled()

    await user.click(screen.getByRole('button', { name: 'Última página' }))
    expect(await screen.findByText('file100.jpg')).toBeInTheDocument() // 140 files → offset 100, 40 rows
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 100, 50)
    expect(screen.getByText('file139.jpg')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Primeira página' }))
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 0, 50)
  })

  it('jumps to a typed page (Enter) with validation', async () => {
    const user = userEvent.setup()
    renderRO()
    await screen.findByText('file0.jpg')
    const input = screen.getByRole('spinbutton', { name: 'Ir para a página' })
    await user.clear(input)
    await user.type(input, '3')
    await user.type(input, '{Enter}')
    expect(await screen.findByText('file100.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 100, 50)
  })

  it('changes the page size through the shared pager', async () => {
    const user = userEvent.setup()
    renderRO()
    await screen.findByText('file0.jpg')
    await user.selectOptions(screen.getByRole('combobox', { name: 'Arquivos por página' }), '25')
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 0, 25))
    expect(await screen.findByText('file24.jpg')).toBeInTheDocument()
    expect(screen.queryByText('file25.jpg')).toBeNull()
  })

  it('switching pack (account/destination) refetches the new pack at page 1', async () => {
    const view = renderRO()
    await screen.findByText('file0.jpg')
    view.rerender(<PackFilesReadonly pack={{ ...pack, accountId: 'acc2' }} name={name} />)
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(
      expect.objectContaining({ accountId: 'acc2' }), 'all', 0, 50))
  })

  it('ignores a late response after the account changes', async () => {
    let finish!: (list: pubApi.Publication[]) => void
    const slow = new Promise<pubApi.Publication[]>(resolve => { finish = resolve })
    vi.mocked(pubApi.listPackPublications).mockReturnValueOnce(slow)
    const view = renderRO()
    view.rerender(<PackFilesReadonly pack={{ ...pack, accountId: 'acc2' }} name={name} />)
    await screen.findByText('file0.jpg')
    await act(async () => { finish(members(100, 1)); await slow })
    expect(screen.getByText('file0.jpg')).toBeInTheDocument()
    expect(screen.queryByText('file100.jpg')).toBeNull()
  })

  it('a failed fetch offers retry and retrying reloads the same page', async () => {
    vi.mocked(pubApi.listPackPublications).mockRejectedValueOnce(new Error('down'))
    const user = userEvent.setup()
    renderRO()
    expect(await screen.findByRole('alert')).toHaveTextContent(i18n.t('publication.pack.loadFailed'))
    expect(screen.queryByText('file0.jpg')).toBeNull() // no stale rows, no stuck panel
    vi.mocked(pubApi.listPackPublications).mockResolvedValue(members(0, 50))
    await user.click(screen.getByRole('button', { name: i18n.t('common.retry') }))
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('a page past the real end steps back instead of a false "no files"', async () => {
    // The pager believed in 140 files but only 100 exist anymore.
    vi.mocked(pubApi.listPackPublications).mockImplementation(async (
      _p: pubApi.PackRef, _f: pubApi.PackFilter, offset: number, limit: number) =>
      members(offset, limit, 100))
    const user = userEvent.setup()
    renderRO()
    await screen.findByText('file0.jpg')
    await user.click(screen.getByRole('button', { name: 'Última página' })) // offset 100 comes back empty
    expect(await screen.findByText('file50.jpg')).toBeInTheDocument() // stepped back to a real page
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 50, 50)
    expect(screen.queryByText(i18n.t('publication.pack.noFiles'))).toBeNull()
  })

  it('saves a file, and changes nothing', async () => {
    const { showModal } = HTMLDialogElement.prototype // jsdom has none
    HTMLDialogElement.prototype.showModal = function () { this.open = true }
    mocks.save.mockResolvedValue(undefined)
    renderRO()
    await userEvent.click(await screen.findByRole('button', { name: 'Ações de file0.jpg' }))
    const items = screen.getAllByRole('menuitem').map(i => i.textContent)
    expect(items).toEqual([i18n.t('saveFile.save'), 'Copiar'])
    await userEvent.click(screen.getByRole('menuitem', { name: i18n.t('saveFile.save') }))
    expect(mocks.save).toHaveBeenCalledWith('/api/publication/intents/m0/file', 'file0.jpg')
    HTMLDialogElement.prototype.showModal = showModal
  })

  it('offers nothing without the permission to save: no selection, no file menu', async () => {
    mocks.canExport = false
    renderRO()
    const file = await screen.findByText('file0.jpg')
    expect(screen.getByRole('treegrid', { name: 'Arquivos de ' + name })).toBeInTheDocument()
    expect(screen.queryByRole('checkbox', { name: 'file0.jpg' })).toBeNull()
    await userEvent.click(file)
    await userEvent.keyboard('{Enter}')
    expect(screen.queryByRole('menu')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Ações de file0.jpg' })).toBeNull()
  })
})
