import { useTranslation } from 'react-i18next'
import { type PackRef, type Publication, type PublicationPack } from '../../../api/publication'
import { FilePager } from './FilePager'
import { usePackPage } from '../../publication/usePackPage'
import { driveRowFromPub, type FileRow } from './files'
import { FilesTable } from './FilesTable'
import type { Row } from './queue'

export function PackFilesReadonly({ pack, name }: Readonly<{ pack: PackRef & Pick<PublicationPack, 'total'>; name: string }>) {
  const { t } = useTranslation()
  const { accountId, logicalId, total } = pack
  const { paging, items, load, failed } = usePackPage(pack, 'all', total)
  const rows: (FileRow & Partial<Row>)[] = (items ?? []).map((p: Publication) => ({
    ...driveRowFromPub(p),
    id: 'drive:' + p.id,
    parentName: name, // the pack folder (panel scope), not the pub's own name
    accountId, logicalId,
  }))
  return <>
    <h3 className="font-semibold truncate">{name}</h3>
    {failed && <p role="alert" className="p-2 text-center text-sm text-red-500">
      {t('publication.pack.loadFailed')}{' '}
      <button type="button" className="underline font-medium" onClick={load}>{t('common.retry')}</button>
    </p>}
    {!failed && items !== null && items.length === 0 && <p className="p-5 text-center">{t('publication.pack.noFiles')}</p>}
    {/* FilesTable only once the page has rows: its own empty state would
        duplicate the empty/failed messages above. */}
    {rows.length > 0 && <FilesTable rows={rows} selected={new Set<string>()} select={() => {}}
      inspect={() => {}} menu={() => {}} disabled showParent={false}/>}
    <FilePager total={total} {...paging} />
  </>
}
