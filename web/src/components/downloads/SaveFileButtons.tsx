import { ExternalLink, HardDriveDownload } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../api/downloads'
import type { Publication } from '../../api/publication'
import { ActionButton } from './ActionButton'
import { useSaveFile } from './useSaveFile'

const icon = <HardDriveDownload className="w-3.5 h-3.5" />

export function SaveDownloadButton({ d, busy, choose }: { readonly d: DownloadEntry; readonly busy: boolean; readonly choose?: () => void }) {
  const { t } = useTranslation()
  const save = useSaveFile()
  // Without a way to show the files, a whole torrent has nothing to offer.
  if (!save.canSave(d) || (d.fileIndex < 0 && !choose)) return null
  return <ActionButton onClick={() => save.saveDownload(d, choose)} disabled={busy || save.busy} variant="info" icon={icon} label={t('saveFile.save')} />
}

export function SavePublicationButtons({ p, name, busy }: { readonly p: Publication; readonly name: string; readonly busy: boolean }) {
  const { t } = useTranslation()
  const save = useSaveFile()
  const disabled = busy || save.busy
  return <>
    {save.canSavePublication(p) && (
      <ActionButton onClick={() => save.savePublication(p, name)} disabled={disabled} variant="info" icon={icon} label={t('saveFile.save')} />
    )}
    {save.canOpenGoogle(p) && (
      <ActionButton onClick={() => save.openGoogle(p)} disabled={disabled} variant="neutral"
        icon={<ExternalLink className="w-3.5 h-3.5" />} label={t('saveFile.openGoogle')} />
    )}
  </>
}
