import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry } from '../../api/downloads'
import type { Publication } from '../../api/publication'
import i18n from '../../lib/i18n'
import { fileIcon, renderFilesTab, type FilesTabProps } from '../downloadInspect/FilesTab'
import { SaveDownloadButton, SavePublicationButtons } from './SaveFileButtons'
import { useSaveFile } from './useSaveFile'

const mocks = vi.hoisted(() => ({
  save: vi.fn(), google: vi.fn(), details: vi.fn(), notify: vi.fn(), notifyError: vi.fn(), canExport: true,
  destinations: [] as { accountId: string; logicalId: string; encrypted?: boolean }[],
}))
vi.mock('../../lib/saveToDevice', async original => ({ ...await original<object>(), saveToDevice: mocks.save, openInGoogle: mocks.google }))
vi.mock('../../api/downloads', async original => ({ ...await original<object>(), downloadDetails: mocks.details }))
vi.mock('../../auth/useCanExport', () => ({ useCanExport: () => mocks.canExport }))
vi.mock('../../auth/AuthContext', () => ({ useAuthOptional: () => ({ user: { id: 1 } }) }))
vi.mock('../Toast', () => ({ useToast: () => ({ notify: mocks.notify, notifyError: mocks.notifyError }) }))
vi.mock('../publication/PublicationContext', () => ({ usePublication: () => ({ destinations: mocks.destinations }) }))

const d = (extra: Partial<DownloadEntry> = {}) => ({ id: 7, userId: 1, infoHash: 'abc', fileIndex: 2, filePath: '/data/Show/a b.mkv', name: 'Show', status: 'completed', ...extra }) as DownloadEntry
const p = (extra: Partial<Publication> = {}) => ({ id: 'pub', state: 'remote_verified', accountId: 'a', logicalId: 'l', name: 'x.mkv', ...extra }) as Publication
const saveLabel = 'Salvar neste dispositivo', googleLabel = 'Abrir no Google Drive'
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))

beforeEach(async () => {
  await i18n.changeLanguage('pt')
  mocks.canExport = true
  mocks.destinations = [{ accountId: 'a', logicalId: 'l' }]
  mocks.save.mockResolvedValue(undefined)
  mocks.google.mockResolvedValue(undefined)
})
afterEach(() => { cleanup(); vi.resetAllMocks() })

describe('SaveDownloadButton', () => {
  it('saves the file under its own name, once at a time', async () => {
    let finish = () => {}
    mocks.save.mockReturnValue(new Promise<void>(r => { finish = r }))
    render(<SaveDownloadButton d={d()} busy={false}/>)
    click(saveLabel)
    expect(mocks.save).toHaveBeenCalledWith('/api/stream/abc/2?download=1', 'a b.mkv')
    expect(screen.getByRole('button')).toBeDisabled()
    finish()
    await waitFor(() => expect(screen.getByRole('button')).toBeEnabled())
  })
  it('shows a refusal', async () => {
    const refused = new Error('não pode')
    mocks.save.mockRejectedValue(refused)
    render(<SaveDownloadButton d={d()} busy={false}/>)
    click(saveLabel)
    await waitFor(() => expect(mocks.notifyError).toHaveBeenCalledWith(refused))
  })
  it('saves the only file of a whole torrent and lets choose among several', async () => {
    const choose = vi.fn()
    render(<SaveDownloadButton d={d({ fileIndex: -2 })} busy={false} choose={choose}/>)
    mocks.details.mockResolvedValueOnce({ torrent: { files: [{ index: 0, path: 'Show/one.mkv' }] } })
    click(saveLabel)
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith('/api/stream/abc/0?download=1', 'one.mkv'))
    await waitFor(() => expect(screen.getByRole('button')).toBeEnabled())
    mocks.details.mockResolvedValueOnce({ torrent: { files: [{ index: 0, path: 'a' }, { index: 1, path: 'b' }] } })
    click(saveLabel)
    await waitFor(() => expect(choose).toHaveBeenCalled())
    expect(mocks.notify).toHaveBeenCalledWith(i18n.t('saveFile.choose'), 'info')
    expect(mocks.save).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.getByRole('button')).toBeEnabled())
    mocks.details.mockResolvedValueOnce({ torrent: null })
    click(saveLabel)
    await waitFor(() => expect(mocks.notifyError).toHaveBeenCalledWith(new Error(i18n.t('saveFile.errors.notFound'))))
    expect(choose).toHaveBeenCalledTimes(1)
  })
  it.each([
    ['unfinished', d({ status: 'downloading' }), true], ['another user\'s', d({ userId: 2 }), true],
    ['kept on Drive', d({ keepSeeding: true }), true], ['whole with nowhere to choose', d({ fileIndex: -2 }), true], ['without the permission', d(), false],
  ])('is not offered: %s', (_, item, allowed) => {
    mocks.canExport = allowed
    render(<SaveDownloadButton d={item} busy={false}/>)
    expect(screen.queryByRole('button')).toBeNull()
  })
})

describe('SavePublicationButtons', () => {
  const show = (item = p()) => render(<SavePublicationButtons p={item} name="Filme.mkv" busy={false}/>)
  it('offers both ways', async () => {
    show()
    click(saveLabel)
    expect(mocks.save).toHaveBeenCalledWith('/api/publication/intents/pub/file', 'Filme.mkv')
    await waitFor(() => expect(screen.getByRole('button', { name: googleLabel })).toBeEnabled())
    click(googleLabel)
    expect(mocks.google).toHaveBeenCalledWith('pub')
    await waitFor(() => expect(screen.getByRole('button', { name: googleLabel })).toBeEnabled())
  })
  it('keeps an encrypted file to JackUI', () => {
    mocks.destinations = [{ accountId: 'a', logicalId: 'l', encrypted: true }]
    show()
    expect(screen.getAllByRole('button').map(b => b.textContent?.trim())).toEqual([saveLabel])
  })
  it.each([
    ['', 'Show/Filme antigo.mkv', 'Filme antigo.mkv'],
    ['', undefined, 'torrent_abc_3'], ['', 'torrent/abc/3', 'torrent_abc_3'], // all an old publication may have
    ['x.mkv', undefined, 'x.mkv'],
  ])('never saves under an empty or meaningless name: %j, %j', async (name, shown, saved) => {
    const { result } = renderHook(() => useSaveFile())
    act(() => result.current.savePublication(p({ name, assetId: 'torrent/abc/3' }), shown))
    await waitFor(() => expect(result.current.busy).toBe(false))
    expect(mocks.save).toHaveBeenCalledWith('/api/publication/intents/pub/file', saved)
  })
  it('offers nothing before the file is there or without the permission', () => {
    show(p({ state: 'publishing' }))
    mocks.canExport = false
    show()
    expect(screen.queryByRole('button')).toBeNull()
  })
})

describe('files of the details dialog', () => {
  const f = (index: number) => ({ index, path: `f${index}.mkv`, size: 10, downloaded: 10, progress: 1, isVideo: true })
  const props = (extra: Partial<FilesTabProps>) => ({
    torrent: { files: [f(0), f(1)] }, syntheticFile: null, filePath: '', fileIndex: -2, fileIcon, siblings: [], adopting: null, onAdopt: vi.fn(), t: i18n.t,
    saverOf: () => undefined, ...extra,
  }) as unknown as FilesTabProps
  it('saves each file that can be, and a whole torrent has nothing left to download', () => {
    const save = vi.fn()
    render(<>{renderFilesTab(props({ saverOf: x => x.index === 1 ? save : undefined }))}</>)
    expect(screen.getAllByRole('button').map(b => b.getAttribute('aria-label'))).toEqual(['Salvar f1.mkv neste dispositivo'])
    click('Salvar f1.mkv neste dispositivo')
    expect(save).toHaveBeenCalled()
    cleanup()
    render(<>{renderFilesTab(props({ saverOf: () => save, saving: true }))}</>)
    screen.getAllByRole('button').forEach(b => expect(b).toBeDisabled())
  })
  it('still offers the files of a partial download that are missing', () => {
    render(<>{renderFilesTab(props({ fileIndex: 0, siblings: [d({ fileIndex: 0 })] }))}</>)
    expect(screen.getAllByRole('button')).toHaveLength(1)
  })
  it('saves the only file known of an inactive torrent', () => {
    render(<>{renderFilesTab(props({ torrent: null, syntheticFile: f(0) as never, saverOf: () => vi.fn() }))}</>)
    expect(screen.getByRole('button', { name: 'Salvar f0.mkv neste dispositivo' })).toBeInTheDocument()
  })
})
