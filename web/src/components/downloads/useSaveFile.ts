import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { downloadDetails, type DownloadEntry } from '../../api/downloads'
import type { Publication } from '../../api/publication'
import { useAuthOptional } from '../../auth/AuthContext'
import { useCanExport } from '../../auth/useCanExport'
import {
  baseName, openInGoogle, opensInGoogle, ownsFile, publicationFileName, publicationFileURL, savableDownload, savablePublication, saveToDevice, torrentFileURL,
} from '../../lib/saveToDevice'
import { usePublication } from '../publication/PublicationContext'
import { useToast } from '../Toast'

/** What may be saved to this device by the current user, and saving it. */
export function useSaveFile() {
  const { t } = useTranslation()
  const { notify, notifyError } = useToast()
  const canExport = useCanExport()
  const userId = useAuthOptional()?.user?.id
  const destinations = usePublication()?.destinations ?? []
  const [busy, setBusy] = useState(false)

  function run(work: Promise<void>) {
    setBusy(true)
    void work.catch(notifyError).finally(() => setBusy(false))
  }

  /** A whole-torrent download does not say how many files it holds. */
  async function saveWhole(d: DownloadEntry, choose?: () => void) {
    const { torrent } = await downloadDetails(d.id)
    const files = torrent?.files ?? []
    if (files.length === 1) return saveToDevice(torrentFileURL(d.infoHash, files[0].index), baseName(files[0].path))
    if (!files.length) throw new Error(t('saveFile.errors.notFound'))
    notify(t('saveFile.choose'), 'info')
    choose?.()
  }

  return {
    busy,
    owns: (d: DownloadEntry) => canExport && ownsFile(d, userId),
    canSave: (d: DownloadEntry) => canExport && savableDownload(d, userId),
    canSavePublication: (p: Publication) => canExport && savablePublication(p),
    canOpenGoogle: (p: Publication) => canExport && opensInGoogle(p, destinations),
    canExport,
    saveFile: (hash: string, index: number, path: string) => run(saveToDevice(torrentFileURL(hash, index), baseName(path))),
    /** choose: shows the files of a torrent that has several. */
    saveDownload: (d: DownloadEntry, choose?: () => void) => run(d.fileIndex >= 0
      ? saveToDevice(torrentFileURL(d.infoHash, d.fileIndex), baseName(d.filePath || d.name)) : saveWhole(d, choose)),
    savePublication: (p: Publication, shown = p.name) => run(saveToDevice(publicationFileURL(p.id), publicationFileName(p, shown))),
    openGoogle: (p: Publication) => run(openInGoogle(p.id)),
  }
}
