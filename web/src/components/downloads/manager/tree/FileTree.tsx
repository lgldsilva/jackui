import { useId, useMemo, useState, type KeyboardEvent, type MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { getFileIndicesUnder } from '../../../../lib/treeSelect'
import { keyNavAction, type FlatRow, type TreeNode } from '../../../../lib/fileTree'
import type { MenuPoint } from '../MenuDialog'
import type { FileRow } from '../files'
import { FileTreeHead } from './FileTreeHead'
import { FileTreeRow, type Opening } from './FileTreeRow'
import { toggleIds, type Totals } from './model'
import { useColumnPrefs } from './useColumnPrefs'
import type { FileTreeView } from './useFileTree'
import { useRowWindow } from './useRowWindow'
import '../files.css'
import './tree.css'

const nothing: Totals = { files: 0, size: 0, progress: 0, selected: 0 }

type Props = Readonly<{
  view: FileTreeView
  rows: readonly FileRow[]
  /** Name of the torrent, for assistive technology. */
  name: string
  selected?: ReadonlySet<string>
  /** Without it the list is read-only and has no checkboxes. */
  select?: (ids: Set<string>) => void
  /** Without it no file has a menu. */
  openMenu?: (row: FileRow, name: string, at: MenuPoint) => void
  /** What opening a file does; without an answer its name is plain text. */
  opens?: (row: FileRow) => Opening | undefined
  open?: (row: FileRow, how: Opening) => void
  busy?: (row: FileRow) => boolean
}>

const rowOf = (el: EventTarget) => (el as HTMLElement).closest<HTMLElement>('[data-i]')
const partOf = (el: EventTarget) => (el as HTMLElement).closest<HTMLElement>('[data-part]')?.dataset.part

/** Moves that jump over rows; the tree's own keys are keyNavAction's. */
function jump(key: string, at: number, last: number, page: number): number | undefined {
  const to: Record<string, number> = { Home: 0, End: last, PageUp: Math.max(0, at - page), PageDown: Math.min(last, at + page) }
  return to[key]
}

const asksMenu = (e: KeyboardEvent) => e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')

/** The files of a torrent as a treegrid. Only the rows on screen are mounted,
 * so the grid itself keeps the focus and names its current row; every action
 * works on the model, not on what is rendered. */
export function FileTree({ view, rows, name, selected, select, openMenu, opens, open, busy }: Props) {
  const { t } = useTranslation()
  const { lines, totals, root, sort, setSort, toggle, kinds } = view
  const base = useId()
  const prefs = useColumnPrefs()
  const [current, setCurrent] = useState('')
  const rowKey = (line: FlatRow) => line.kind === 'dir' ? 'd:' + line.node.path : 'f:' + rows[line.node.file.index].id
  const active = useMemo(() => lines.findIndex(l => rowKey(l) === current), [lines, rows, current]) // eslint-disable-line react-hooks/exhaustive-deps -- rowKey only reads rows
  const win = useRowWindow(lines.length)
  const rendered = active >= win.start && active < win.end

  const choose = (node: TreeNode) => select?.(toggleIds(selected ?? new Set(), getFileIndicesUnder(node).map(i => rows[i].id)))
  /** False when the file cannot be opened. */
  function openFile(line: FlatRow): boolean {
    const row = line.kind === 'file' ? rows[line.node.file.index] : undefined
    const how = row && opens?.(row)
    if (how) open?.(row, how)
    return !!how
  }
  function menuAt(i: number, grid: HTMLElement, x: number, y: number) {
    const line = lines[i]
    if (line.kind === 'file') openMenu?.(rows[line.node.file.index], line.node.name, { x, y, opener: grid })
  }
  function menuUnder(i: number, grid: HTMLElement, el: Element) {
    const box = el.getBoundingClientRect()
    menuAt(i, grid, box.left, box.bottom)
  }
  function goTo(i: number) {
    setCurrent(rowKey(lines[i]))
    win.reveal(i)
  }
  /** What a click on the row's body does. */
  function activate(line: FlatRow) {
    if (line.kind === 'dir') toggle(line.node.path)
    else choose(line.node)
  }

  function onClick(e: MouseEvent<HTMLElement>) {
    const grid = e.currentTarget
    const part = partOf(e.target)
    if (part === 'all') return choose(root)
    const el = rowOf(e.target)
    if (!el) return
    const i = Number(el.dataset.i)
    grid.focus({ preventScroll: true }) // first: focusing names the first row
    setCurrent(rowKey(lines[i]))
    if (part === 'menu') menuUnder(i, grid, e.target as Element)
    else if (part === 'check') choose(lines[i].node)
    else if (part !== 'open' || !openFile(lines[i])) activate(lines[i])
  }

  function onContextMenu(e: MouseEvent<HTMLElement>) {
    const el = rowOf(e.target)
    if (!el || !openMenu || el.dataset.kind !== 'file') return
    e.preventDefault()
    const i = Number(el.dataset.i)
    setCurrent(rowKey(lines[i]))
    menuAt(i, e.currentTarget, e.clientX, e.clientY)
  }

  function press(e: KeyboardEvent<HTMLElement>, i: number): boolean {
    const line = lines[i]
    const row = e.currentTarget.querySelector(`[data-i="${i}"]`) ?? e.currentTarget
    const enter = e.key === 'Enter' && line.kind === 'file'
    if (asksMenu(e) || enter) {
      if (!enter || !openFile(line)) menuUnder(i, e.currentTarget, row)
      return true
    }
    if (e.key === ' ' && select) {
      choose(line.node)
      return true
    }
    const to = jump(e.key, i, lines.length - 1, win.page)
    const action = to === undefined ? keyNavAction(lines, i, e.key) : { type: 'focus' as const, index: to }
    if (action.type === 'focus') goTo(action.index)
    if (action.type === 'toggle') toggle(action.path)
    return action.type !== 'none' || e.key.startsWith('Arrow')
  }

  function onKeyDown(e: KeyboardEvent<HTMLElement>) {
    const own = e.target === e.currentTarget || rowOf(e.target)
    if (!own || !lines.length || e.ctrlKey || e.metaKey || e.altKey) return
    if (press(e, Math.max(0, active))) e.preventDefault()
  }

  return <div className="dm-scroll" ref={win.scroller} onScroll={win.onScroll}>
    <div role="treegrid" tabIndex={0} className="dm-grid ft" data-flat={!view.folders} style={{ gridTemplateColumns: `34px ${prefs.template} 44px` }}
      aria-label={t('manager.tree.label', { name })} aria-rowcount={lines.length + 1} aria-multiselectable={!!select}
      aria-activedescendant={rendered ? base + active : undefined}
      onFocus={e => { if (e.target === e.currentTarget && active < 0 && lines.length) setCurrent(rowKey(lines[0])) }}
      onClick={onClick} onContextMenu={onContextMenu} onKeyDown={onKeyDown}>
      <FileTreeHead prefs={prefs} sort={sort} setSort={setSort} all={totals.get('') ?? nothing} selectAll={select && lines.length ? () => choose(root) : undefined}/>
      {win.before > 0 && <div className="ft-gap" role="presentation" style={{ height: win.before }}/>}
      {lines.slice(win.start, win.end).map((line, k) => {
        const i = win.start + k
        const row = line.kind === 'file' ? rows[line.node.file.index] : undefined
        const sums = line.kind === 'dir' ? totals.get(line.node.path) : undefined
        return <FileTreeRow key={rowKey(line)} id={base + i} index={i} line={line} row={row} totals={sums} kind={line.kind === 'file' ? kinds[line.node.file.index] : undefined} shown={prefs.shown}
          active={i === active} checked={row ? !!selected?.has(row.id) : !!sums?.files && sums.selected === sums.files}
          selectable={!!select} menu={!!openMenu} opens={row && opens?.(row)} busy={!!row && !!busy?.(row)}/>
      })}
      {win.after > 0 && <div className="ft-gap" role="presentation" style={{ height: win.after }}/>}
    </div>
    {!lines.length && <p className="p-5 text-center">{t(view.filtering ? 'downloads.page.noFilesFilter' : 'manager.tree.empty')}</p>}
  </div>
}
