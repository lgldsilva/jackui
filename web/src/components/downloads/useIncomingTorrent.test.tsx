import { act, cleanup, createEvent, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../lib/i18n'
import { receiveMagnet, takeIncoming } from '../../lib/incomingQueue'

const api = vi.hoisted(() => ({ streamAdd: vi.fn(), streamAddTorrentFile: vi.fn() }))
const toast = vi.hoisted(() => ({ notify: vi.fn(), notifyError: vi.fn() }))
vi.mock('../../api/client', async () => ({
  ...(await vi.importActual<typeof import('../../api/client')>('../../api/client')), ...api,
}))
vi.mock('../Toast', () => ({ notify: toast.notify, useToast: () => toast }))

import { DropOverlay } from './DropOverlay'
import { useIncomingTorrent } from './useIncomingTorrent'

const HASH = 'a'.repeat(40)
const M = `magnet:?xt=urn:btih:${HASH}`
const M2 = `magnet:?xt=urn:btih:${'b'.repeat(40)}`
const LINK = 'http://jackett:9117/dl/x/?id=1'
const info = { infoHash: HASH, name: 'Pack', totalSize: 7, files: [] }
const torrent = (name = 'a.torrent') => new File(['x'], name)

const setLoading = vi.fn()
const setTarget = vi.fn()

function Page({ allowed = true }: { readonly allowed?: boolean }) {
  const inc = useIncomingTorrent({ allowed, setLoading, setDownloadTarget: setTarget })
  return (
    <>
      <div id="route-root">
        <section data-testid="page" {...inc.dropHandlers}>
          {inc.isDragging && <DropOverlay />}
          <input aria-label="field" /><div contentEditable data-testid="rich" suppressContentEditableWarning>x</div>
          <button onClick={() => inc.openAdd()}>add</button><button onClick={inc.closeAdd}>close</button>
        </section>
      </div>
      <button>player</button>
      {inc.adding && <output>{JSON.stringify({ files: inc.adding.files?.map(f => f.name) ?? null, text: inc.adding.text })}</output>}
    </>
  )
}
const adding = () => { const el = screen.queryByRole('status'); return el && JSON.parse(el.textContent ?? '') }
const page = () => screen.getByTestId('page')
const overlay = () => screen.queryByText(i18n.t('downloads.page.dropOverlayTitle'))

function paste(target: Element, text?: string): Event {
  const e = createEvent.paste(target, { clipboardData: text === undefined ? null : { getData: () => text } })
  fireEvent(target, e)
  return e
}
const transfer = (data: Record<string, string>, files: File[] = []) => ({
  files, items: [{}], types: Object.keys(data), getData: (type: string) => data[type] ?? '',
})
function drop(target: Element, data: Record<string, string>, files: File[] = []): Event {
  const e = createEvent.drop(target, { dataTransfer: transfer(data, files) })
  fireEvent(target, e)
  return e
}

beforeEach(() => {
  vi.clearAllMocks()
  api.streamAdd.mockResolvedValue(info)
  api.streamAddTorrentFile.mockResolvedValue({ ...info, seeders: 3, peers: 4 })
  takeIncoming()
})
afterEach(cleanup)

describe('Add button and queued links', () => {
  it('opens empty from the button and closes', () => {
    render(<Page />)
    fireEvent.click(screen.getByText('add'))
    expect(adding()).toEqual({ files: null, text: '' })
    fireEvent.click(screen.getByText('close'))
    expect(adding()).toBeNull()
  })

  it('opens pre-filled with a magnet queued before the page mounted, asking the server nothing', () => {
    receiveMagnet(M)
    render(<Page />)
    expect(adding()).toEqual({ files: null, text: M })
    act(() => receiveMagnet(M2))
    expect(adding()).toEqual({ files: null, text: M2 })
    expect(api.streamAdd).not.toHaveBeenCalled()
  })

  it('does not open for a read-only account', () => {
    receiveMagnet(M)
    render(<Page allowed={false} />)
    expect(adding()).toBeNull()
  })
})

describe('paste', () => {
  it('opens the dialog pre-filled with every source', () => {
    render(<Page />)
    expect(paste(document.body, `${M}\nhttps://e.com/a.torrent\n${'b'.repeat(40)}`).defaultPrevented).toBe(true)
    expect(adding()).toEqual({ files: null, text: `${M}\nhttps://e.com/a.torrent\n${M2}` })
    expect(api.streamAdd).not.toHaveBeenCalled()
  })

  it('leaves other text and empty clipboards alone', () => {
    render(<Page />)
    expect(paste(document.body, 'hello https://e.com/').defaultPrevented).toBe(false)
    expect(paste(document.body).defaultPrevented).toBe(false)
    expect(adding()).toBeNull()
  })

  it('leaves fields, the player and open dialogs alone', () => {
    render(<Page />)
    for (const target of [screen.getByLabelText('field'), screen.getByTestId('rich'), screen.getByText('player')]) {
      expect(paste(target, M).defaultPrevented).toBe(false)
    }
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    document.body.append(dialog)
    expect(paste(document.body, M).defaultPrevented).toBe(false)
    dialog.remove()
    expect(adding()).toBeNull()
  })

  it('does nothing for a read-only account', () => {
    render(<Page allowed={false} />)
    expect(paste(document.body, M).defaultPrevented).toBe(false)
  })

  it('says when the list was cut', () => {
    render(<Page />)
    paste(document.body, Array.from({ length: 60 }, (_, i) => `https://e.com/${i}.torrent`).join('\n'))
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.truncated', { max: 50 }), 'error')
    expect(adding().text.split('\n')).toHaveLength(50)
  })
})

describe('drag and drop', () => {
  it('shows the overlay for outside drags only', () => {
    render(<Page />)
    fireEvent.dragEnter(page(), { dataTransfer: transfer({}) })
    expect(overlay()).toBeInTheDocument()
    fireEvent.dragOver(page(), { dataTransfer: transfer({}) })
    fireEvent.dragLeave(page(), { dataTransfer: transfer({}) })
    expect(overlay()).toBeNull()
    fireEvent.dragEnter(page(), { dataTransfer: transfer({ 'application/x-jackui-internal': '1' }) })
    expect(overlay()).toBeNull()
  })

  it('resolves one magnet, one file or one link into the download dialog', async () => {
    render(<Page />)
    drop(page(), { 'text/plain': M })
    await waitFor(() => expect(setTarget).toHaveBeenLastCalledWith(expect.objectContaining({ title: 'Pack', magnetUri: M, link: '', seeders: 0 })))
    drop(page(), {}, [torrent('A.TORRENT')])
    await waitFor(() => expect(setTarget).toHaveBeenLastCalledWith(expect.objectContaining({ magnetUri: M, seeders: 3, leechers: 4 })))
    drop(page(), { 'text/uri-list': LINK })
    await waitFor(() => expect(setTarget).toHaveBeenLastCalledWith(expect.objectContaining({ magnetUri: '', link: LINK, infoHash: HASH })))
    expect(api.streamAdd).toHaveBeenLastCalledWith(LINK)
    expect(setLoading).toHaveBeenLastCalledWith(false)
  })

  it('shows why the server refused the link', async () => {
    api.streamAdd.mockRejectedValue(new Error('refused'))
    render(<Page />)
    drop(page(), { 'text/uri-list': LINK })
    await waitFor(() => expect(toast.notifyError).toHaveBeenCalled())
    expect(setTarget).not.toHaveBeenCalled()
  })

  it('opens the add dialog for several items, naming what it left out', () => {
    render(<Page />)
    drop(page(), { 'text/plain': `${M}\n${M2}` }, [torrent(), torrent('photo.png')])
    expect(adding()).toEqual({ files: ['a.torrent'], text: `${M}\n${M2}` })
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.skippedFiles', { count: 1 }), 'error')
    drop(page(), { 'text/plain': `${M}\n${M2}` })
    expect(adding().files).toBeNull()
  })

  it('refuses unsupported content out loud', () => {
    render(<Page />)
    drop(page(), { 'text/plain': 'some words' })
    drop(page(), {}, [torrent('photo.png')])
    expect(toast.notify.mock.calls).toEqual(Array(2).fill([i18n.t('downloads.page.dropOnlyTorrentOrMagnet'), 'error']))
  })

  it('says when a dropped list was cut', () => {
    render(<Page />)
    drop(page(), { 'text/plain': Array.from({ length: 60 }, (_, i) => `https://e.com/${i}.torrent`).join('\n') })
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.truncated', { max: 50 }), 'error')
  })

  it('refuses a read-only account', () => {
    render(<Page allowed={false} />)
    expect(drop(page(), { 'text/plain': M }).defaultPrevented).toBe(true)
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.readOnly'), 'error')
    expect(api.streamAdd).not.toHaveBeenCalled()
  })

  it('ignores drags that started in the page and text dropped on a field', () => {
    render(<Page />)
    const setData = vi.fn()
    fireEvent.dragStart(page(), { dataTransfer: { setData } })
    expect(setData).toHaveBeenCalledWith('application/x-jackui-internal', '1')
    drop(page(), { 'application/x-jackui-internal': '1', 'text/plain': M })
    expect(drop(screen.getByLabelText('field'), { 'text/plain': 'words' }).defaultPrevented).toBe(false)
    expect(toast.notify).not.toHaveBeenCalled()
    expect(api.streamAdd).not.toHaveBeenCalled()
  })
})
