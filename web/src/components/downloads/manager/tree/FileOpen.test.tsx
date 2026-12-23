import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { DownloadEntry } from '../../../../api/client'
import i18n from '../../../../lib/i18n'
import type { Content, Row } from '../queue'
import { Files } from './Files'

vi.mock('../../../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('../../../Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError: vi.fn() }) }))
vi.mock('../../../publication/PublicationContext', () => ({ usePublication: () => undefined }))
vi.mock('../../../publication/usePublicationActions', () => ({ usePublicationActions: () => ({ busyId: null, error: '' }) }))
const preview = vi.hoisted(() => vi.fn())
vi.mock('../../../FilePreviewModal', () => ({
  default: (p: { filePath: string; onClose: () => void }) => { preview(p); return <button onClick={p.onClose}>vendo {p.filePath}</button> },
}))

const hash = 'a'.repeat(40)
const entry = (id: number, name: string, extra: Partial<DownloadEntry> = {}) => ({
  id, userId: 1, infoHash: hash, fileIndex: id, filePath: 'Show/' + name, fileSize: id * 100, name: 'Show', magnet: 'magnet:?x',
  status: 'completed', bytesDownloaded: 100, progress: 1, ...extra,
}) as DownloadEntry
const files = [entry(1, 'c.jpg'), entry(2, 'a.jpg'), entry(3, 'b.png', { status: 'downloading', progress: 0.4 }), entry(4, 'd.png'), entry(5, 'leia.txt'), entry(6, 'x.mkv')]
const onPlay = vi.fn()
const content = { activeTab: 'all', drive: { items: [], packs: [], reload: vi.fn() }, openLocalFor: () => undefined, onPlay } as unknown as Content
const element = (list = files, readonly = false) => <Files row={{ id: 'r', name: 'Show', hash, files: list } as Row} content={content} readonly={readonly}/>
const name = (file: string) => fireEvent.click(screen.getByText(file))

beforeEach(async () => { await i18n.changeLanguage('pt') })
afterEach(() => { cleanup(); vi.clearAllMocks(); localStorage.clear() })

it('opens an image among the complete images of the list, in its order', async () => {
  const view = render(element())
  name('c.jpg')
  await screen.findByText('vendo Show/c.jpg')
  const props = preview.mock.lastCall![0]
  expect(props).toMatchObject({ infoHash: hash, fileIdx: 1, fileSize: 100, imageStart: 1 })
  expect(props.canEdit).toBeFalsy()
  expect(props.imageItems.map((i: { label: string }) => i.label)).toEqual(['Show/a.jpg', 'Show/c.jpg', 'Show/d.png'])
  expect(props.imageItems[1].url).toContain(`/api/stream/${hash}/1`)
  view.rerender(element(files.slice(1))) // a poll that no longer lists it
  fireEvent.click(screen.getByText('vendo Show/c.jpg'))
  expect(screen.queryByText(/^vendo/)).toBeNull()
})

it('shows a text, plays a video, and never both', async () => {
  render(element(files, true)) // a guest too
  name('leia.txt')
  await screen.findByText('vendo Show/leia.txt')
  expect(preview.mock.lastCall![0].fileIdx).toBe(5)
  expect(onPlay).not.toHaveBeenCalled()
  name('x.mkv')
  expect(onPlay).toHaveBeenCalledWith(expect.objectContaining({ id: 6, fileIndex: 6 }))
})

it('offers to view it from the menu', async () => {
  const { showModal } = HTMLDialogElement.prototype
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  render(element())
  fireEvent.click(screen.getByRole('button', { name: 'Ações de leia.txt' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Ver', hidden: true }))
  expect(await screen.findByText('vendo Show/leia.txt')).toBeInTheDocument()
  HTMLDialogElement.prototype.showModal = showModal
})
