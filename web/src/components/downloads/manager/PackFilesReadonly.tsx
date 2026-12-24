import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { PackRef, PublicationPack } from '../../../api/publication'
import { usePackPage } from '../../publication/usePackPage'
import { useSaveFile } from '../useSaveFile'
import { FilePager } from './FilePager'
import { driveRowFromPub, type FileRow } from './files'
import type { MenuPoint } from './MenuDialog'
import type { Content } from './queue'
import { FileMenu } from './tree/FileMenu'
import { FileTree } from './tree/FileTree'
import { useFileActions } from './tree/useFileActions'
import { useFileTree } from './tree/useFileTree'

const none: ReadonlySet<string> = new Set()

// Enough for the actions that change nothing, the only ones offered here.
const nowhere = { activeTab: 'archived', openLocalFor: () => undefined, drive: { reload: async () => {} } } as unknown as Content
const noPreview = () => {}

/** One server page of a Drive pack: its files can be saved, not changed. Its names carry no
 * folder, so the page lists as a plain, sortable list. */
export function PackFilesReadonly({ pack, name }: Readonly<{ pack: PackRef & Pick<PublicationPack, 'total'>; name: string }>) {
  const { t } = useTranslation()
  const { paging, items, load, failed } = usePackPage(pack, 'all', pack.total)
  const rows = useMemo(() => (items ?? []).map(driveRowFromPub), [items])
  return <>
    <h3 className="font-semibold truncate">{name}</h3>
    {failed && <p role="alert" className="p-2 text-center text-sm text-red-500">
      {t('publication.pack.loadFailed')}{' '}
      <button type="button" className="underline font-medium" onClick={load}>{t('common.retry')}</button>
    </p>}
    {!failed && items !== null && items.length === 0 && <p className="p-5 text-center">{t('publication.pack.noFiles')}</p>}
    {/* Mounted only with rows: its own empty text would repeat the ones above. */}
    {rows.length > 0 && <Page key={paging.page} rows={rows} name={name}/>}
    <FilePager total={pack.total} {...paging} />
  </>
}

function Page({ rows, name }: Readonly<{ rows: FileRow[]; name: string }>) {
  const view = useFileTree(rows, [name], none, false)
  const [menu, setMenu] = useState<{ at: MenuPoint; id: string; name: string }>()
  const actions = useFileActions({ content: nowhere, readonly: true, files: rows.length, view: noPreview })
  const { canExport } = useSaveFile()
  const target = menu && rows.find(r => r.id === menu.id)
  return <>
    <FileTree view={view} rows={rows} name={name} openMenu={canExport ? (row, file, at) => setMenu({ at, name: file, id: row.id }) : undefined}/>
    {target && <FileMenu menu={menu.at} row={target} name={menu.name} actions={actions.plan(target)}
      run={(id, value) => actions.run(target, id, value)} close={() => setMenu(undefined)}/>}
  </>
}
