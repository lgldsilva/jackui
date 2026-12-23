import { useMemo, useState } from 'react'
import { DrivePublicationList } from '../../../publication/DrivePublicationList'
import { FileListContext } from '../../CardParts'
import { FilesActions } from '../FilesActions'
import { liveSwarmVisible, type FileRow } from '../files'
import type { MenuPoint } from '../MenuDialog'
import { PackFilesReadonly } from '../PackFilesReadonly'
import { useKnownFiles, useParentFiles } from '../useParentFiles'
import type { Content, Row, Scope } from '../queue'
import { FileMenu } from './FileMenu'
import { FileTree } from './FileTree'
import { FileTreeBar } from './FileTreeBar'
import { openAction } from './fileActions'
import { useFileActions } from './useFileActions'
import { useFilePreview } from './useFilePreview'
import { useFileTree } from './useFileTree'

type Props = Readonly<{
  row: Row; content: Content; scope?: Scope; refresh?: () => Promise<void>
  /** Guest or archived list. */
  readonly: boolean
  onKnownFiles?: (parent: Row, names: string[]) => void
}>

// A Drive pack is paged by the server, so its card keeps listing its files; a
// read-only session gets the same pages without any action.
export function Files(p: Props) {
  const { row: { pack }, content: c } = p
  if (!pack) return <TorrentFiles {...p}/>
  if (p.readonly) return <PackFilesReadonly pack={pack} name={pack.folder}/>
  return <FileListContext.Provider value="pack">
    <DrivePublicationList activeTab={c.activeTab} downloads={[]} drive={{ reload: c.drive.reload, items: [], packs: [pack] }}/>
  </FileListContext.Provider>
}

function TorrentFiles({ row: r, content: c, scope, readonly, refresh = async () => {}, onKnownFiles }: Props) {
  // Only this torrent's files: a partial download never lists its siblings.
  const { rows, paths } = useParentFiles(r, c.activeTab)
  const [selected, setSelected] = useState(() => new Set<string>())
  const [menu, setMenu] = useState<{ at: MenuPoint; id: string; name: string }>()
  const names = useMemo(() => [r.name, r.live?.name, r.files[0]?.name].filter((n): n is string => !!n), [r])
  const view = useFileTree(rows, names, selected)
  const preview = useFilePreview(rows, view.root)
  const actions = useFileActions({ content: c, readonly, files: rows.length, view: preview.show })
  // The queue's search finds a torrent by its files once they are known.
  const whole = r.files.some(f => f.fileIndex === -2) || (!r.files.length && !r.pub && liveSwarmVisible(r))
  useKnownFiles({ row: r, rows, paths, enabled: whole }, onKnownFiles)
  // The selection may hold files of closed folders or left out by the filter.
  const chosen = rows.filter(x => selected.has(x.id))
  // By id: a poll replaces the row while its menu is open.
  const target = menu && rows.find(x => x.id === menu.id)
  const openMenu = (row: FileRow, name: string, at: MenuPoint) => setMenu({ at, name, id: row.id })
  return <>
    <div className="dm-file-head">
      <h3 className="font-semibold truncate" title={r.name}>{r.name}</h3>
      <FileTreeBar view={view} total={rows.length} chosen={chosen.length}/>
      {scope && !readonly && chosen.length > 0 && <div className="dm-file-actions">
        <FilesActions rows={chosen} scope={scope} content={c} disabled={false} refresh={refresh}/>
      </div>}
    </div>
    {actions.error && <p role="alert" className="text-xs text-red-500">{actions.error}</p>}
    <FileTree view={view} rows={rows} name={r.name} selected={selected} select={readonly ? undefined : setSelected}
      openMenu={openMenu} opens={openAction} open={actions.run} busy={actions.busy}/>
    {target && <FileMenu menu={menu.at} row={target} name={menu.name} actions={actions.plan(target)}
      run={(id, value) => actions.run(target, id, value)} close={() => setMenu(undefined)}/>}
    {preview.modal}
  </>
}
