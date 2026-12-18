import { createContext, useContext } from 'react'
import { useTranslation } from 'react-i18next'
import { Info } from 'lucide-react'
import type { TorrentInfo } from '../../api/client'
import { TorrentConnections } from '../TorrentConnections'

export const DriveSwarms = createContext<ReadonlyMap<string, TorrentInfo>>(new Map())

export function DriveTorrentDetails({ hash, domains }: {
  readonly hash: string
  readonly domains?: readonly string[]
}) {
  const { t } = useTranslation()
  const live = useContext(DriveSwarms).get(hash)
  if (!hash) return null
  return <details className="text-xs text-text-secondary open:basis-full">
    <summary className="cursor-pointer list-none inline-flex items-center gap-1 py-1">
      <Info aria-hidden className="w-4 h-4" />{t('player.modal.torrentInfo')}
    </summary>
    {live ? <TorrentConnections info={live} /> : <p>{t('downloads.page.swarmUnknown')}</p>}
    {!!domains?.length && <p className="break-all">{t('downloads.page.originalTrackers')} · {[...new Set(domains)].join(', ')}</p>}
    <code className="break-all">{hash}</code>
  </details>
}
