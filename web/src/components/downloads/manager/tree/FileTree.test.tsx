import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import i18n from '../../../../lib/i18n'
import { save } from '../../../../lib/storage'
import type { FileRow } from '../files'
import { FileTree } from './FileTree'
import { FileTreeBar } from './FileTreeBar'
import { useFileTree } from './useFileTree'

const file = (path: string, extra: Partial<FileRow> = {}): FileRow => ({
  id: path, kind: 'local', name: path.split('/').pop()!, parentName: 'Show', hash: 'a', state: 'downloading',
  size: 100, progress: 50, parent: 'file', files: [], sourcePath: 'Show/' + path, ...extra,
})
const season = [
  file('S1/e1.mkv', { size: 300, progress: 100, state: 'completed' }), file('S1/e10.mkv', { size: 200, state: 'paused' }), file('S1/e2.mkv', { size: 100 }),
  file('S1/Subs/e1.srt', { size: 1 }), file('S2/e1.mkv', { down: 2048, eta: 60 }), file('notes.txt', { size: 5, state: 'failed', progress: 0 }),
]

type Options = { readonly?: boolean; openMenu?: (...args: unknown[]) => void; busy?: (r: FileRow) => boolean; open?: (...args: unknown[]) => void }
const opens = (r: FileRow) => r.name.endsWith('.mkv') ? 'play' : r.name.endsWith('.srt') ? 'view' : undefined
function List({ rows, readonly, openMenu, busy, open }: { rows: FileRow[] } & Options) {
  const [selected, setSelected] = useState(() => new Set<string>())
  const view = useFileTree(rows, ['Show'], selected)
  return <>
    <FileTreeBar view={view} total={rows.length} chosen={selected.size}/>
    <FileTree view={view} rows={rows} name="Show" selected={selected} select={readonly ? undefined : setSelected} openMenu={openMenu as never} opens={open && opens} open={open} busy={busy}/>
  </>
}
const show = (rows = season, options: Options = {}) => render(<List rows={rows} {...options}/>)
const grid = () => screen.getByRole('treegrid', { name: 'Arquivos de Show' })
const lines = () => [...document.querySelectorAll<HTMLElement>('.ft-row')]
const names = () => lines().map(r => r.querySelector('.truncate')!.textContent)
const line = (name: string) => lines().find(r => r.querySelector('.truncate')!.textContent === name)!
const box = (name: string) => within(line(name)).getByRole<HTMLInputElement>('checkbox')
const current = () => document.getElementById(grid().getAttribute('aria-activedescendant') ?? '')?.querySelector('.truncate')?.textContent
const status = () => screen.getByRole('status').textContent
const openColumns = () => fireEvent.click(screen.getByRole('button', { name: i18n.t('manager.columns') }))
const column = (name: string) => screen.getByRole('menuitemcheckbox', { name, hidden: true })
const press = (...keys: string[]) => { for (const key of keys) fireEvent.keyDown(grid(), { key }) }

const { showModal } = HTMLDialogElement.prototype // jsdom has none
beforeAll(() => { HTMLDialogElement.prototype.showModal = function () { this.open = true } })
afterAll(() => { HTMLDialogElement.prototype.showModal = showModal })
beforeEach(async () => { await i18n.changeLanguage('pt') })
afterEach(() => { cleanup(); localStorage.clear() })

describe('tree', () => {
  it('lists folders first in natural order, with what they add up to', () => {
    show()
    expect(names()).toEqual(['S1', 'Subs', 'e1.srt', 'e1.mkv', 'e2.mkv', 'e10.mkv', 'S2', 'e1.mkv', 'notes.txt'])
    expect(line('S1')).toHaveTextContent('4 arquivos')
    expect(line('S1').querySelector('progress')).toHaveAttribute('value', expect.stringMatching(/^74/))
    expect(line('S1')).toHaveAttribute('aria-level', '1')
    expect(line('e1.srt')).toHaveAttribute('aria-level', '3')
    expect(line('e10.mkv')).toHaveTextContent('Pausado')
    expect(status()).toBe('6 arquivos')
    // Phones have no columns: one line with the facts, speed only while it moves.
    const phone = (el: Element) => el.querySelector('.ft-sub')!.textContent
    expect(phone(line('S1'))).toBe('4 arquivos · 74% · 601 B')
    expect(phone(line('e2.mkv'))).toBe('50% · Baixando · 100 B')
    expect(phone(line('S2').nextElementSibling!)).toBe('50% · Baixando · ↓ 2 KB/s · 100 B')
  })
  it('shows an upload rate as going up', () => {
    show([file('a.mkv', { up: 1024 })])
    expect(line('a.mkv').querySelector('.ft-sub')).toHaveTextContent('↑ 1 KB/s')
  })
  it('is a plain list, without folder controls, for a torrent without folders', () => {
    show([file('only.mkv', { size: 0 })])
    expect(names()).toEqual(['only.mkv'])
    expect(line('only.mkv')).toHaveTextContent('—')
    expect(screen.queryByRole('button', { name: 'Expandir todas as pastas' })).toBeNull()
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(grid()).toHaveAttribute('data-flat', 'true')
  })
  it('opens and closes one folder, or all of them', () => {
    show()
    fireEvent.click(line('S1'))
    expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
    expect(line('S1')).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(screen.getByRole('button', { name: 'Recolher todas as pastas' }))
    expect(names()).toEqual(['S1', 'S2', 'notes.txt'])
    fireEvent.click(line('S2'))
    expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
    fireEvent.click(screen.getByRole('button', { name: 'Expandir todas as pastas' }))
    expect(names()).toHaveLength(9)
  })
  it('keeps open folders, selection and current row when a poll brings new numbers', () => {
    const view = show()
    fireEvent.click(line('S2'))
    fireEvent.click(line('notes.txt'))
    view.rerender(<List rows={season.map(r => ({ ...r, progress: 100 }))}/>)
    expect(names()).toHaveLength(8)
    expect(box('notes.txt')).toBeChecked()
    expect(current()).toBe('notes.txt')
    expect(line('S1').querySelector('progress')).toHaveAttribute('value', '100')
  })
})

describe('columns', () => {
  it('sorts inside each folder and flips on a second click', () => {
    show()
    const size = () => screen.getByRole('columnheader', { name: /^Tamanho/ })
    fireEvent.click(within(size()).getByRole('button'))
    expect(size()).toHaveAttribute('aria-sort', 'descending') // the biggest first
    expect(names().slice(0, 6)).toEqual(['S1', 'Subs', 'e1.srt', 'e1.mkv', 'e10.mkv', 'e2.mkv'])
    fireEvent.click(within(size()).getByRole('button'))
    expect(size()).toHaveAttribute('aria-sort', 'ascending')
    expect(names()).toEqual(['S2', 'e1.mkv', 'S1', 'Subs', 'e1.srt', 'e2.mkv', 'e10.mkv', 'e1.mkv', 'notes.txt'])
    fireEvent.click(screen.getByRole('button', { name: /^Estado/ }))
    expect(names().slice(0, 6)).toEqual(['S1', 'Subs', 'e1.srt', 'e2.mkv', 'e10.mkv', 'e1.mkv'])
  })
  it('keeps speed and time left as optional columns, remembered in the browser', () => {
    show()
    expect(screen.queryByRole('columnheader', { name: 'Velocidade' })).toBeNull()
    openColumns()
    fireEvent.click(column('Velocidade'))
    expect(column('Velocidade')).toBeChecked() // still open, to pick more
    fireEvent.click(column(i18n.t('manager.eta')))
    expect(line('S2').nextElementSibling).toHaveTextContent('2 KB/s')
    fireEvent.click(screen.getByRole('button', { name: /^Velocidade/ }))
    cleanup()
    show()
    expect(screen.getByRole('columnheader', { name: 'Velocidade' })).toBeInTheDocument()
    openColumns()
    fireEvent.click(screen.getByRole('menuitem', { name: i18n.t('manager.reset'), hidden: true }))
    expect(screen.queryByRole('columnheader', { name: 'Velocidade' })).toBeNull()
  })
  it('shows when a finished file completed, and survives a broken preference', () => {
    save('downloads.tree.hidden', 'oops')
    show([file('a.mkv', { completedAt: '2026-01-02T10:00:00Z', up: 1024 }), file('b.mkv', { eta: 60, predictedAt: Date.parse('2026-03-04T10:00:00') })])
    openColumns()
    fireEvent.click(column(i18n.t('manager.eta')))
    expect(line('a.mkv').querySelector('.ft-eta')!.textContent).toBe('Jan 02')
    expect(line('b.mkv').querySelector<HTMLElement>('.ft-eta span')!.title).toMatch(/^Previsão/i)
  })
  it('renders the speed as a dash when a file has none, and no prediction it cannot date', () => {
    save('downloads.tree.hidden', [])
    show([file('a.mkv', { eta: 60 }), file('b.mkv')])
    expect(line('a.mkv').querySelector('.ft-rate')!.textContent).toBe('—')
    expect(line('a.mkv').querySelector('.ft-eta span')).not.toHaveAttribute('title')
    expect(line('b.mkv').querySelector('.ft-eta')!.textContent).toBe('—')
  })
  it('resizes a column by dragging, within bounds', () => {
    show()
    const handle = document.querySelector<HTMLElement>('.dm-size .dm-handle')!
    Object.assign(handle, { setPointerCapture: vi.fn() })
    fireEvent.pointerDown(handle, { clientX: 100, pointerId: 1 })
    act(() => handle.onpointermove!({ clientX: 150 } as PointerEvent))
    expect(grid().style.gridTemplateColumns).toContain('140px')
    act(() => handle.onpointermove!({ clientX: -900 } as PointerEvent))
    expect(grid().style.gridTemplateColumns).toContain('68px')
    handle.onlostpointercapture!({} as PointerEvent)
    expect(handle.onpointermove).toBeNull()
  })
})

describe('filter', () => {
  const type = (value: string) => fireEvent.change(screen.getByRole('textbox', { name: 'Filtrar arquivos' }), { target: { value } })
  it('keeps the folders of what matches, counts it, and gives the previous view back', async () => {
    show()
    fireEvent.click(line('S1'))
    type('srt')
    await waitFor(() => expect(names()).toEqual(['S1', 'Subs', 'e1.srt']))
    expect(status()).toBe('1 de 6 arquivos')
    fireEvent.click(line('Subs'))
    expect(names()).toEqual(['S1', 'Subs'])
    fireEvent.click(screen.getByRole('button', { name: 'Recolher todas as pastas' }))
    expect(names()).toEqual(['S1'])
    fireEvent.click(screen.getByRole('button', { name: 'Limpar filtro' }))
    await waitFor(() => expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt']))
  })
  it('selects only the matches of a folder, and says when nothing matches', async () => {
    show()
    type('e1')
    await waitFor(() => expect(names()).not.toContain('e2.mkv'))
    fireEvent.click(box('S1').parentElement!)
    type('zzz')
    expect(await screen.findByText(i18n.t('downloads.page.noFilesFilter'))).toBeInTheDocument()
    expect(screen.queryByRole('checkbox', { name: 'Selecionar todos os arquivos' })).toBeNull()
    press('ArrowDown') // nothing to move to
    fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Escape' })
    await waitFor(() => expect(names()).toHaveLength(9))
    expect(status()).toBe('6 arquivos · 3 selecionados')
    expect(box('e2.mkv')).not.toBeChecked()
    expect(box('e10.mkv')).toBeChecked()
  })
})

describe('filters and order', () => {
  const button = (name: string | RegExp) => screen.getByRole('button', { name })
  const pick = (name: RegExp) => fireEvent.click(screen.getByRole('menuitemcheckbox', { name, hidden: true }))
  const sortBy = (name: string) => {
    fireEvent.click(button(/^Ordenar por/))
    fireEvent.click(screen.getByRole('menuitemradio', { name, hidden: true }))
  }
  it('filters by kind, state and size, and drops each filter on its own', () => {
    show()
    fireEvent.click(line('S1')) // a filter opens what has a match
    fireEvent.click(button('Filtros'))
    pick(/^Legenda/)
    pick(/^Vídeo/) // still open; kinds add up
    expect(names()).toEqual(['S1', 'Subs', 'e1.srt', 'e1.mkv', 'e2.mkv', 'e10.mkv', 'S2', 'e1.mkv'])
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Incompletos', hidden: true }))
    expect(status()).toBe('4 de 6 arquivos')
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'A partir de 1 MB', hidden: true }))
    expect(screen.getByText(i18n.t('downloads.page.noFilesFilter'))).toBeInTheDocument()
    fireEvent.click(button('Tirar o filtro A partir de 1 MB'))
    fireEvent.click(button('Tirar o filtro Incompletos'))
    fireEvent.click(button('Tirar o filtro Vídeo'))
    expect(names()).toEqual(['S1', 'Subs', 'e1.srt'])
    fireEvent.click(button('Limpar tudo'))
    expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
  })
  it('selects what is listed, and says what the actions also reach', () => {
    show()
    fireEvent.click(box('notes.txt').parentElement!)
    fireEvent.click(button('Filtros'))
    pick(/^Legenda/)
    fireEvent.click(screen.getByRole('checkbox', { name: 'Selecionar todos os arquivos' }))
    expect(status()).toBe('1 de 6 arquivos · 2 selecionados · 1 fora do filtro')
  })
  it('puts the biggest file of the torrent on top without folders, and remembers it', () => {
    show()
    sortBy('Tamanho')
    fireEvent.click(button('Sem pastas'))
    expect(names()).toEqual(['e1.mkv', 'e10.mkv', 'e1.mkv', 'e2.mkv', 'notes.txt', 'e1.srt'])
    expect(lines()[0]).toHaveTextContent('S1')
    expect(lines()[4].querySelector('.ft-dir')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Expandir todas as pastas' })).toBeNull()
    sortBy('Crescente')
    expect(names()[0]).toBe('e1.srt')
    cleanup()
    show()
    expect(names()[0]).toBe('e1.srt')
    sortBy('Nome')
    expect(lines().slice(0, 2).map(l => l.querySelector('.ft-dir')!.textContent)).toEqual(['S1', 'S2']) // same name: by path
    fireEvent.click(button('Sem pastas'))
    expect(names()[0]).toBe('S1')
  })
  it('sorts by kind, with its own column', () => {
    show()
    fireEvent.click(button('Sem pastas'))
    sortBy('Tipo')
    expect(names().slice(-2)).toEqual(['e1.srt', 'notes.txt'])
    expect(line('e1.srt').querySelector('.ft-kind')).toHaveTextContent('Legenda')
  })
  it('falls back to the name when the saved order makes no sense', () => {
    save('downloads.tree.sort', { id: 'gone', dir: 3 })
    save('downloads.tree.flat', 'oops')
    show()
    expect(screen.getByRole('columnheader', { name: /^Nome/ })).toHaveAttribute('aria-sort', 'ascending')
    expect(names()[0]).toBe('S1')
  })
})

describe('selection', () => {
  it('selects every file under a folder, closed subfolders included, in three states', async () => {
    const user = userEvent.setup()
    show()
    await user.click(line('Subs'))
    await user.click(box('S1').parentElement!)
    expect(status()).toBe('6 arquivos · 4 selecionados')
    expect(box('S1')).toBeChecked()
    expect(line('S1')).toHaveAttribute('aria-selected', 'true')
    await user.click(line('e2.mkv')) // the row itself toggles the file
    expect(box('S1')).toBePartiallyChecked()
    expect(status()).toBe('6 arquivos · 3 selecionados')
  })
  it('selects and clears everything from the header', async () => {
    const user = userEvent.setup()
    show()
    const all = screen.getByRole('checkbox', { name: 'Selecionar todos os arquivos' })
    await user.click(all)
    expect(status()).toBe('6 arquivos · 6 selecionados')
    await user.click(all)
    expect(status()).toBe('6 arquivos')
  })
})

describe('keyboard', () => {
  it('moves, closes, opens and selects without leaving the grid', () => {
    show()
    fireEvent.focus(grid())
    expect(current()).toBe('S1')
    press('ArrowDown', 'ArrowDown')
    expect(current()).toBe('e1.srt')
    press('ArrowLeft')
    expect(current()).toBe('Subs')
    press('ArrowLeft')
    expect(names()).not.toContain('e1.srt')
    press('ArrowRight')
    expect(names()).toContain('e1.srt')
    press('ArrowRight')
    expect(current()).toBe('e1.srt')
    press('End')
    expect(current()).toBe('notes.txt')
    press(' ')
    expect(box('notes.txt')).toBeChecked()
    press('Home', ' ')
    expect(box('S1')).toBeChecked()
    press('Enter')
    expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
    press('PageDown')
    expect(current()).toBe('notes.txt')
    press('PageUp', 'ArrowUp')
    expect(current()).toBe('S1')
  })
  it('leaves shortcuts, other keys and the header controls alone', () => {
    show()
    fireEvent.focus(grid())
    fireEvent.keyDown(grid(), { key: 'ArrowDown', ctrlKey: true })
    fireEvent.keyDown(screen.getByRole('button', { name: /^Nome/ }), { key: 'ArrowDown' })
    expect(fireEvent.keyDown(grid(), { key: 'x' })).toBe(true)
    expect(current()).toBe('S1')
  })
  it('opens the file menu with Enter, Shift+F10 and the menu key; a folder has none', () => {
    const openMenu = vi.fn()
    show(season, { openMenu })
    press('End', 'Enter', 'ContextMenu')
    fireEvent.keyDown(grid(), { key: 'F10', shiftKey: true })
    expect(openMenu).toHaveBeenCalledTimes(3)
    expect(openMenu).toHaveBeenLastCalledWith(season[5], 'notes.txt', expect.objectContaining({ opener: grid() }))
    press('Home', 'ContextMenu')
    expect(openMenu).toHaveBeenCalledTimes(3)
  })
})

describe('opening', () => {
  const name = (file: string) => line(file).querySelector<HTMLElement>('[data-part=open]')
  it('opens a file from its name, and marks it from the rest of the row', () => {
    const open = vi.fn()
    show(season, { open })
    expect(name('e2.mkv')).toHaveAttribute('title', 'Tocar: S1/e2.mkv')
    fireEvent.click(within(name('e2.mkv')!).getByText('e2.mkv'))
    expect(open).toHaveBeenCalledWith(season[2], 'play')
    expect(box('e2.mkv')).not.toBeChecked()
    expect(current()).toBe('e2.mkv')
    fireEvent.click(name('e1.srt')!)
    expect(open).toHaveBeenLastCalledWith(season[3], 'view')
    fireEvent.click(line('e2.mkv').querySelector('.ft-size')!)
    fireEvent.click(box('e10.mkv').parentElement!)
    expect(status()).toBe('6 arquivos · 2 selecionados')
    expect(open).toHaveBeenCalledTimes(2)
  })
  it('marks from the name what cannot be opened, and still folds a folder', () => {
    const open = vi.fn()
    show(season, { open })
    expect(name('notes.txt')).toBeNull()
    fireEvent.click(within(line('notes.txt')).getByText('notes.txt'))
    expect(box('notes.txt')).toBeChecked()
    fireEvent.click(within(line('S1')).getByText('S1'))
    expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
    expect(open).not.toHaveBeenCalled()
  })
  it('opens with Enter; the menu keys, and Enter on what does not open, show the menu', () => {
    const open = vi.fn(), openMenu = vi.fn()
    show(season, { open, openMenu })
    press('Home', 'ArrowDown', 'ArrowDown', 'Enter')
    expect(open).toHaveBeenCalledWith(season[3], 'view')
    expect(openMenu).not.toHaveBeenCalled()
    press('ContextMenu', 'End', 'Enter')
    expect(openMenu).toHaveBeenCalledTimes(2)
    expect(open).toHaveBeenCalledTimes(1)
  })
  it('opens in a read-only list too', () => {
    const open = vi.fn()
    show(season, { open, readonly: true })
    fireEvent.click(name('e2.mkv')!)
    expect(open).toHaveBeenCalledTimes(1)
  })
})

describe('menu', () => {
  it('opens from the row button and with a right click, never on a folder', () => {
    const openMenu = vi.fn()
    show(season, { openMenu, busy: r => r.name === 'e2.mkv' })
    fireEvent.click(screen.getByRole('button', { name: 'Ações de notes.txt' }))
    fireEvent.contextMenu(line('notes.txt'), { clientX: 9, clientY: 8 })
    fireEvent.contextMenu(line('S1'))
    expect(openMenu).toHaveBeenCalledTimes(2)
    expect(openMenu).toHaveBeenLastCalledWith(season[5], 'notes.txt', expect.objectContaining({ x: 9, y: 8 }))
    expect(box('notes.txt')).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Ações de e2.mkv' })).toBeDisabled()
  })
})

it('says when there is no file', () => {
  show([])
  expect(screen.getByText('Nenhum arquivo para mostrar')).toBeInTheDocument()
})

it('a read-only list browses but selects nothing', () => {
  show(season, { readonly: true })
  expect(within(grid()).queryByRole('checkbox', { name: 'notes.txt' })).toBeNull()
  fireEvent.click(line('notes.txt'))
  fireEvent.click(line('S1'))
  expect(names()).toEqual(['S1', 'S2', 'e1.mkv', 'notes.txt'])
  expect(line('notes.txt')).not.toHaveAttribute('aria-selected')
  press('Home', ' ')
  expect(names()).toHaveLength(9) // Space opens a folder when there is no selection
})

it('stays fluid with 14,000 files: few rows mounted, the whole model selected', () => {
  const rows = Array.from({ length: 14_000 }, (_, i) => file(`Dir ${Math.floor(i / 100)}/f${i}.jpg`))
  const timed = (what: string, run: () => void) => {
    const start = performance.now()
    run()
    const ms = Math.round(performance.now() - start)
    console.info(`14,000 files, ${what}: ${ms} ms`)
    expect(ms).toBeLessThan(5000) // generous: a shared CI machine
  }
  timed('first render', () => show(rows))
  expect(names().length).toBeLessThan(60) // of 140 closed folders
  timed('expand all', () => fireEvent.click(screen.getByRole('button', { name: 'Expandir todas as pastas' })))
  expect(lines().length).toBeLessThan(70)
  expect(grid()).toHaveAttribute('aria-rowcount', '14141')
  timed('select a folder', () => fireEvent.click(box('Dir 0').parentElement!))
  expect(status()).toBe('14.000 arquivos · 100 selecionados')
  timed('select all', () => fireEvent.click(screen.getByRole('checkbox', { name: 'Selecionar todos os arquivos' })))
  expect(status()).toBe('14.000 arquivos · 14.000 selecionados')
  timed('jump to the end', () => press('End'))
  expect(current()).toBe('f13999.jpg')
  timed('no folders', () => fireEvent.click(screen.getByRole('button', { name: 'Sem pastas' })))
  expect(grid()).toHaveAttribute('aria-rowcount', '14001')
  fireEvent.click(screen.getByRole('button', { name: 'Filtros' }))
  timed('filter by state', () => fireEvent.click(screen.getByRole('menuitemradio', { name: 'Incompletos', hidden: true })))
  expect(lines().length).toBeLessThan(70)
})
