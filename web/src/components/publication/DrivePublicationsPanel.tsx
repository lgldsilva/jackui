import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CloudUpload, CheckCircle2, AlertCircle, Loader2 } from 'lucide-react'
import { listPublications, type Publication } from '../../api/publication'
import type { DownloadEntry } from '../../api/client'
import { publicationAssetId, publicationTone } from '../../lib/publication'
import { formatBytes } from '../../lib/format'
import { usePublication } from './PublicationContext'

const POLL_MS = 15_000

// DrivePublicationsPanel lists the user's publications while any is pending.
export function DrivePublicationsPanel({ downloads }: { readonly downloads: readonly DownloadEntry[] }) {
  const { t } = useTranslation()
  const names = useMemo(() => new Map(downloads.map(d => [publicationAssetId(d.infoHash, d.fileIndex), d.name])), [downloads])
  const nameOf = (assetId: string) => names.get(assetId)
  const ctx = usePublication()
  const [items, setItems] = useState<Publication[]>([])
  const version = ctx?.version ?? 0
  const enabled = ctx !== null

  useEffect(() => {
    if (!enabled) return
    let alive = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = () => {
      listPublications()
        .then(list => {
          if (!alive) return
          setItems(list)
          if (list.some(p => publicationTone(p.state) === 'pending')) timer = setTimeout(load, POLL_MS)
        })
        .catch(() => { if (alive) timer = setTimeout(load, POLL_MS) })
    }
    load()
    return () => { alive = false; if (timer) clearTimeout(timer) }
  }, [enabled, version])

  if (!enabled || items.length === 0) return null
  return (
    <section className="bg-surface-secondary border border-default rounded-xl p-3 flex flex-col gap-2" aria-label={t('publication.panelTitle')}>
      <h2 className="text-sm font-semibold text-text-primary flex items-center gap-1.5">
        <CloudUpload className="w-4 h-4" /> {t('publication.panelTitle')}
      </h2>
      <ul className="flex flex-col gap-1">
        {items.slice(0, 20).map(p => {
          const tone = publicationTone(p.state)
          return (
            <li key={p.id} className="flex items-center gap-2 text-xs">
              {tone === 'ok' && <CheckCircle2 className="w-3.5 h-3.5 text-green-500 flex-shrink-0" />}
              {tone === 'error' && <AlertCircle className="w-3.5 h-3.5 text-red-500 flex-shrink-0" />}
              {tone === 'pending' && <Loader2 className="w-3.5 h-3.5 text-cyan-500 animate-spin flex-shrink-0" />}
              <span className="text-text-primary truncate min-w-0 flex-1" title={nameOf(p.assetId) ?? p.assetId}>{nameOf(p.assetId) ?? p.assetId}</span>
              <span className="text-text-muted flex-shrink-0">{p.logicalId}</span>
              <span className="text-text-muted flex-shrink-0">{formatBytes(p.contentSize)}</span>
              <span className={`flex-shrink-0 ${tone === 'error' ? 'text-red-500' : 'text-text-secondary'}`} title={p.failure}>
                {t(`publication.state.${tone}`)}
              </span>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
