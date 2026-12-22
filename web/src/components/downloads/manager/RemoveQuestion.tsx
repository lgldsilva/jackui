import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { isArchived } from '../../../lib/archive'
import { formatBytesOrDash } from '../../../lib/format'
import type { Row } from './queue'

const sizeOf = (rows: readonly Row[]) => formatBytesOrDash(rows.reduce((sum, r) => sum + r.size, 0))

/** Body of the removal dialog. The tick starts off every time: deleting files
 * is chosen for these torrents, never remembered. leftOut: some of them also have
 * archived items, which this removal does not reach. */
export function RemoveQuestion({ rows, leftOut, onFiles }: Readonly<{ rows: readonly Row[]; leftOut?: boolean; onFiles: (v: boolean) => void }>) {
  const { t } = useTranslation()
  const [files, setFiles] = useState(false)
  const id = useId()
  const local = rows.filter(r => r.files.length > 0)
  const size = sizeOf(rows)
  return <div className="space-y-3">
    <p className="break-words">{rows.length === 1
      ? t('manager.remove.one', { name: rows[0].name, size })
      : t('manager.remove.many', { count: rows.length, size })}</p>
    {rows.some(r => r.risk) && <p className="text-amber-500">{t('downloads.page.hrSummary')}.{t('downloads.page.hrWarning')}</p>}
    <label htmlFor={id} className="flex items-center gap-2 min-h-[44px] cursor-pointer font-medium">
      <input id={id} type="checkbox" className="w-4 h-4 accent-red-500" checked={files} aria-describedby={id + '-scope'}
        onChange={e => { setFiles(e.target.checked); onFiles(e.target.checked) }}/>
      {t('manager.remove.files')}
    </label>
    <p id={id + '-scope'} className={files ? 'text-red-400' : 'text-text-secondary'}>
      {t('manager.remove.scope', { count: local.length, size: sizeOf(local) })}
    </p>
    {local.some(r => r.files.some(isArchived)) && <p className="text-text-secondary">{t('manager.remove.archivedNote')}</p>}
    {leftOut && <p className="text-text-secondary">{t('manager.remove.archivedLeft')}</p>}
  </div>
}
