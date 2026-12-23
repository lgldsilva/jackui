import { ChevronRight, Folder, FolderOpen, MoreHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { FlatRow } from '../../../../lib/fileTree'
import { triStateOf } from '../../../../lib/treeSelect'
import { fileIcon } from '../../../files/fileIcon'
import { PLAYER_VIDEO_RE } from '../../../player/playerFormat'
import type { FileRow } from '../files'
import { columns, percent, rateText, sizeText, type Column, type Line } from './columns'
import type { Kind } from './fileFilter'
import { fileState, type Totals } from './model'

/** Checkbox with the third state, which is not a JSX attribute. The grid
 * handles the click, on the box as on the cell around it. */
export function TriCheckbox({ total, chosen, label, tabIndex = -1 }: Readonly<{
  total: number; chosen: number; label: string; tabIndex?: number
}>) {
  const state = triStateOf(total, chosen)
  return <input type="checkbox" readOnly tabIndex={tabIndex} aria-label={label} checked={state === 'all'}
    ref={el => { if (el) el.indeterminate = state === 'some' }}/>
}

export type Opening = 'play' | 'view'
const openLabel = { play: 'downloads.page.play', view: 'manager.tree.view' }

function NameCell({ line, opens }: Readonly<{ line: FlatRow; opens?: Opening }>) {
  const { t } = useTranslation()
  const { node } = line
  // Only the list without folders has a file with a folder at the first level.
  const folder = line.depth === 0 && node.path.slice(0, -node.name.length - 1)
  if (line.kind === 'file') return <>
    <span className="ft-twist"/>
    <span className={opens ? 'ft-open' : 'ft-file'} data-part={opens && 'open'} title={opens ? `${t(openLabel[opens])}: ${node.path}` : node.path}>
      {fileIcon({ path: node.path, isVideo: PLAYER_VIDEO_RE.test(node.path) })}
      <span className="truncate">{node.name}</span>
    </span>
    {folder && <small className="ft-dir" title={folder}>{folder}</small>}
  </>
  const Icon = line.expanded ? FolderOpen : Folder
  return <>
    <span className="ft-twist"><ChevronRight size={15} aria-hidden data-open={line.expanded}/></span>
    <Icon size={16} className="ft-folder" aria-hidden/>
    <span className="truncate" title={node.path}>{node.name}</span>
  </>
}

/** Phones have no columns: the same facts on a second line. */
function useSummary() {
  const { t } = useTranslation()
  return (l: Line) => [
    l.totals && t('manager.tree.files', { count: l.totals.files }),
    `${Math.floor(percent(l))}%`, l.row && t(`manager.tree.states.${fileState(l.row)}`), rateText(l), sizeText(l),
  ].filter(Boolean).join(' · ')
}

export type RowProps = Readonly<{
  id: string; index: number; line: FlatRow; row?: FileRow; totals?: Totals; kind?: Kind
  shown: readonly Column[]; active: boolean; checked: boolean; selectable: boolean; menu: boolean; opens?: Opening; busy: boolean
}>

/** One folder or file. It has no handlers: the grid listens for all rows and
 * tells the parts apart by data-part. */
export function FileTreeRow({ id, index, line, row, totals, kind, shown, active, checked, selectable, menu, opens, busy }: RowProps) {
  const { t } = useTranslation()
  const summary = useSummary()
  const { node, depth } = line
  const data: Line = { node, row, totals, kind }
  return <div id={id} role="row" className="ft-row" data-i={index} data-kind={line.kind} data-active={active} data-checked={checked}
    aria-level={depth + 1} aria-rowindex={index + 2} aria-expanded={line.kind === 'dir' ? line.expanded : undefined}
    aria-selected={selectable ? checked : undefined} style={{ '--ft-depth': depth } as React.CSSProperties}>
    <div role="gridcell" className="ft-check" data-part="check">
      {selectable && <TriCheckbox label={node.name} total={totals?.files ?? 1} chosen={totals?.selected ?? Number(checked)}/>}
    </div>
    <div role="gridcell" className="ft-name">
      <NameCell line={line} opens={opens}/>
      {totals && <small className="ft-count">{t('manager.tree.files', { count: totals.files })}</small>}
    </div>
    {columns.filter(c => c.id !== 'name' && shown.includes(c.id)).map(c =>
      <div key={c.id} role="gridcell" className={'ft-cell ft-' + c.id}>{c.render(data, t)}</div>)}
    <div role="gridcell" className="ft-sub">{summary(data)}</div>
    <div role="gridcell" className="ft-more">{row && menu && <button type="button" tabIndex={-1} data-part="menu" aria-haspopup="menu" disabled={busy}
      aria-label={t('manager.tree.actions', { name: node.name })} title={t('manager.menu.more')}><MoreHorizontal size={17} aria-hidden/></button>}</div>
  </div>
}
