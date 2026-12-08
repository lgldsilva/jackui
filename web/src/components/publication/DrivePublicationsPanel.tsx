import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CloudUpload } from 'lucide-react'
import { cancelPublication, listPublications, type Publication } from '../../api/publication'
import type { DownloadEntry } from '../../api/client'
import { downloadAssetId, publicationTone } from '../../lib/publication'
import { errMessage } from '../../lib/errMessage'
import { usePublication } from './PublicationContext'
import { PublicationRow } from './PublicationRow'

const POLL_MS = 15_000

// DrivePublicationsPanel lists the user's publications while any is pending.
export function DrivePublicationsPanel({ downloads }: { readonly downloads: readonly DownloadEntry[] }) {
  const { t } = useTranslation()
  const names = useMemo(() => new Map(downloads.map(d => [downloadAssetId(d), d.name])), [downloads])
  const nameOf = (assetId: string) => names.get(assetId)
  const ctx = usePublication()
  const [items, setItems] = useState<Publication[]>([])
  // Bumped after a cancel so the list reloads (and polling restarts).
  const [reload, setReload] = useState(0)
  const [cancelling, setCancelling] = useState<string | null>(null)
  const [cancelError, setCancelError] = useState('')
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
  }, [enabled, version, reload])

  const cancel = (id: string) => {
    setCancelling(id)
    setCancelError('')
    cancelPublication(id)
      .catch(e => setCancelError(t('publication.cancelFailed', { reason: errMessage(e) })))
      .finally(() => { setCancelling(null); setReload(r => r + 1) })
  }

  if (!enabled || items.length === 0) return null
  return (
    <section className="bg-surface-secondary border border-default rounded-xl p-3 flex flex-col gap-2" aria-label={t('publication.panelTitle')}>
      <h2 className="text-sm font-semibold text-text-primary flex items-center gap-1.5">
        <CloudUpload className="w-4 h-4" /> {t('publication.panelTitle')}
      </h2>
      <ul className="flex flex-col gap-1">
        {items.slice(0, 20).map(p => (
          <PublicationRow key={p.id} p={p} fallbackName={nameOf(p.assetId)} cancelling={cancelling === p.id} onCancel={cancel} />
        ))}
      </ul>
      {cancelError && <p role="alert" className="text-xs text-red-500">{cancelError}</p>}
    </section>
  )
}
