import { useEffect, useState } from 'react'
import axios from 'axios'
import { useTranslation } from 'react-i18next'
import { CloudUpload, Loader2 } from 'lucide-react'
import { Sheet } from '../Sheet'
import type { DownloadEntry } from '../../api/client'
import { publishDownload, type PublicationDestination } from '../../api/publication'
import { destinationKey, parseDestinationKey, publicationErrorKey } from '../../lib/publication'

// PublishToDriveModal asks which granted destination a completed download
// goes to; the server re-checks ownership and the grant.
export default function PublishToDriveModal({ download, destinations, onClose, onPublished }: {
  readonly download: DownloadEntry | null
  readonly destinations: readonly PublicationDestination[]
  readonly onClose: () => void
  readonly onPublished: () => void
}) {
  const { t } = useTranslation()
  const [choice, setChoice] = useState('')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    setMsg(null)
    setBusy(false)
    setChoice(destinations.length > 0 ? destinationKey(destinations[0]) : '')
  }, [download, destinations])

  if (!download) return null

  const submit = async () => {
    const dest = parseDestinationKey(choice)
    if (!dest) return
    setBusy(true); setMsg(null)
    try {
      await publishDownload(download.id, dest)
      setMsg({ ok: true, text: t('publication.queued') })
      onPublished()
    } catch (e) {
      const response = axios.isAxiosError<{ error?: unknown }>(e) ? e.response : undefined
      setMsg({ ok: false, text: t(publicationErrorKey(response?.status, response?.data?.error)) })
    } finally { setBusy(false) }
  }

  return (
    <Sheet open onClose={onClose} size="sm" title={t('publication.title')} icon={<CloudUpload className="w-4 h-4" />}>
      <div className="flex flex-col gap-3">
        <p className="text-sm text-text-primary break-all">{download.name}</p>
        <p className="text-xs text-text-secondary">{t('publication.experimental')}</p>
        <label className="flex flex-col gap-1 text-xs text-text-secondary">
          {t('publication.destination')}
          <select value={choice} onChange={e => setChoice(e.target.value)} disabled={busy}
            className="bg-surface border border-default rounded-lg px-3 py-2 text-sm text-text-primary focus:outline-none focus:border-cyan-500">
            {destinations.map(d => (
              <option key={destinationKey(d)} value={destinationKey(d)}>{d.logicalId} · {d.accountId}</option>
            ))}
          </select>
        </label>
        <button onClick={submit} disabled={busy || !choice || msg?.ok === true}
          className="flex items-center gap-1.5 text-sm bg-cyan-600 hover:bg-cyan-500 disabled:opacity-50 text-white rounded-lg px-3 py-2 self-start">
          {busy ? <Loader2 className="w-4 h-4 animate-spin" /> : <CloudUpload className="w-4 h-4" />} {t('publication.publish')}
        </button>
        {msg && <span role="status" className={`text-xs ${msg.ok ? 'text-green-500' : 'text-red-500'}`}>{msg.text}</span>}
      </div>
    </Sheet>
  )
}
