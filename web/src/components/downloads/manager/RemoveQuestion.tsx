import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { RemovalPreview } from '../../../api/downloadRemoval'
import { isArchived } from '../../../lib/archive'
import { formatBytesOrDash } from '../../../lib/format'
import type { Row } from './queue'

const sizeOf = (rows: readonly Row[]) => rows.reduce((sum, r) => sum + r.size, 0)

/** Body of the removal dialog. The tick starts off, or on when this
 * removal was asked with the files (Shift+Delete): it is chosen for these
 * torrents, never remembered, and offered only with the
 * server's word on what goes: the page may not have loaded it all. leftOut: some of them also have
 * archived items, which this removal does not reach, as far as the page knows: the server's
 * count wins, since they may have been archived elsewhere. */
export function RemoveQuestion({ warning, rows, preview, leftOut, withFiles = false, onFiles }: Readonly<{ warning?: string; rows: readonly Row[]; preview?: RemovalPreview; leftOut?: boolean; withFiles?: boolean; onFiles: (v: boolean) => void }>) {
  const { t } = useTranslation()
  const [files, setFiles] = useState(withFiles)
  const id = useId()
  const local = rows.filter(r => r.files.length > 0)
  const localSize = preview?.size ?? sizeOf(local)
  const archived = preview?.archived ?? local.flatMap(r => r.files).filter(isArchived).length
  const archivedStay = preview?.archivedLeft === undefined ? leftOut : preview.archivedLeft > 0
  const mixed = archived > 0 && (preview?.archivedLeft ?? 0) > 0 // each note alone would contradict the other
  const size = formatBytesOrDash(localSize + sizeOf(rows.filter(r => !r.files.length)))
  return <div className="space-y-3">
    <p className="break-words">{rows.length === 1
      ? t('manager.remove.one', { name: rows[0].name, size })
      : t('manager.remove.many', { count: rows.length, size })}</p>
    {warning && <p className="text-amber-500">{warning}</p>}
    {warning === undefined && rows.some(r => r.risk) && <p className="text-amber-500">{t('downloads.page.hrSummary')}.{t('downloads.page.hrWarning')}</p>}
    {preview ? <>
      <label htmlFor={id} className="flex items-center gap-2 min-h-[44px] cursor-pointer font-medium">
        <input id={id} type="checkbox" className="w-4 h-4 accent-red-500" checked={files} aria-describedby={id + '-scope'}
          onChange={e => { setFiles(e.target.checked); onFiles(e.target.checked) }}/>
        {t('manager.remove.files')}
      </label>
      <p id={id + '-scope'} className={files ? 'text-red-400' : 'text-text-secondary'}>
        {t('manager.remove.scope', { count: preview.torrents, size: formatBytesOrDash(localSize) })}
      </p>
    </> : <p className="text-text-secondary">{t('manager.remove.noPreview')}</p>}
    {mixed ? <p className="text-text-secondary">{t('manager.remove.archivedMixed', { gone: archived, kept: preview?.archivedLeft })}</p> : <>
      {preview && archived > 0 && <p className="text-text-secondary">{t('manager.remove.archivedNote')}</p>}
      {archivedStay && <p className="text-text-secondary">{t('manager.remove.archivedLeft')}</p>}
    </>}
  </div>
}
