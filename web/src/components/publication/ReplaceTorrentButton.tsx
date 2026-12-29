import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FileUp, Loader2 } from 'lucide-react'
import { replacePackTorrent, type PackRef } from '../../api/publication'
import { serverText } from '../../lib/serverText'
import { ActionButton } from '../downloads/ActionButton'

const refusals: ReadonlyMap<string, string> = new Map(Object.entries({
  'the original .torrent is not on this server': 'noOriginal',
  'this .torrent does not describe the same files': 'mismatch',
  'this .torrent has none of the seed trackers in the settings': 'tracker',
  'the new torrent is already open on this server; remove it first': 'active',
  'another user already replaced this .torrent': 'taken',
  'replace the .torrent on the main server: this node does not seed from Drive': 'elsewhere',
  'invalid .torrent file': 'invalid',
}))

// Sends the .torrent a tracker issued again for the pack: the files on Drive
// stay where they are and seed under the new one.
export function ReplaceTorrentButton({ pack, disabled }: { readonly pack: PackRef; readonly disabled: boolean }) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)

  const send = async (file: File) => {
    setBusy(true)
    setResult(null)
    try {
      const { undone } = await replacePackTorrent(pack, file)
      setResult({ ok: true, text: t(undone ? 'publication.pack.replace.undone' : 'publication.pack.replace.done') })
    } catch (e) {
      const text = serverText(e)
      const known = refusals.get(text)
      setResult({ ok: false, text: t('publication.pack.replace.failed', { reason: known ? t(`publication.pack.replace.reasons.${known}`) : text }) })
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
      {result && (
        <p role={result.ok ? 'status' : 'alert'} className={`basis-full text-xs ${result.ok ? 'text-text-muted' : 'text-red-500'}`}>{result.text}</p>
      )}
    </>
  )
}
