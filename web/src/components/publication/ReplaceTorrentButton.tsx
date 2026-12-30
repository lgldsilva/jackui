import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FileUp, Loader2 } from 'lucide-react'
import { replacePackTorrent, type PackRef, type PublicationPack } from '../../api/publication'
import { packKey } from '../../lib/drivePacks'
import { serverText } from '../../lib/serverText'
import { ActionButton } from '../downloads/ActionButton'

const refusals: ReadonlyMap<string, string> = new Map(Object.entries({
  'the original .torrent is not on this server': 'noOriginal',
  'this .torrent does not describe the same files': 'mismatch',
  'this .torrent has none of the seed trackers in the settings': 'tracker',
  'the new torrent is already open on this server; remove it first': 'active',
  'replace the .torrent on the main server: this node does not seed from Drive': 'elsewhere',
  'invalid .torrent file': 'invalid',
}))

// Sends the .torrent a tracker issued again for the pack: the files on Drive
// stay where they are and seed under the new one.
export function ReplaceTorrentButton({ pack, disabled }: { readonly pack: PackRef & Pick<PublicationPack, 'replacementStatus'>; readonly disabled: boolean }) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string; key: string } | null>(null)
  const key = packKey(pack)
  const current = result?.key === key ? result : null
  const status = pack.replacementStatus
  const live = status && t(`publication.pack.replace.status.${status}`)

  const send = async (file: File) => {
    setBusy(true)
    setResult(null)
    try {
      const { undone } = await replacePackTorrent(pack, file)
      setResult({ ok: true, key, text: t(undone ? 'publication.pack.replace.undone' : 'publication.pack.replace.status.saved') })
    } catch (e) {
      const text = serverText(e)
      const known = refusals.get(text) ?? 'unknown'
      setResult({ ok: false, key, text: t('publication.pack.replace.failed', { reason: t(`publication.pack.replace.reasons.${known}`) }) })
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <input ref={input} type="file" accept=".torrent,application/x-bittorrent" className="hidden"
        aria-label={t('publication.pack.replace.pick')}
        onChange={e => {
          const file = e.target.files?.[0]
          e.target.value = '' // the same file may be picked again
          if (file) void send(file)
        }} />
      <ActionButton onClick={() => input.current?.click()} disabled={disabled || busy} variant="neutral"
        icon={busy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <FileUp className="w-3.5 h-3.5" />}
        label={t('publication.pack.replace.button')} title={t('publication.pack.replace.hint')} />
      {current && (
        <p role={current.ok ? 'status' : 'alert'} className={`basis-full text-xs ${current.ok ? 'text-text-muted' : 'text-red-500'}`}>
          {current.text}{' '}
          <button type="button" className="underline" onClick={() => setResult(null)}>{t('common.dismiss')}</button>
        </p>
      )}
      {live && live !== current?.text && (
        <p role={current ? undefined : 'status'} className="basis-full text-xs text-text-muted">{live}</p>
      )}
    </>
  )
}
