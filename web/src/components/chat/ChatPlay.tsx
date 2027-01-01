import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2, Play } from 'lucide-react'
import type { SearchResult, StreamFile } from '../../api/client'
import { pickChatFiles, type FileIntent } from '../../lib/chatFiles'
import { FilesErrorNotice } from '../FilesErrorNotice'
import { useTorrentFiles } from '../files/useTorrentFiles'
import { usePlayer } from '../PlayerProvider'
import { Sheet } from '../Sheet'
import TorrentContentsModal from '../TorrentContentsModal'
import type { ChatDownload } from './types'

/** The one video to open for the request; undefined when the person must choose. */
export function videoToPlay(files: readonly StreamFile[], intent: FileIntent, release: string): number | undefined {
  const videos = files.filter(file => file.isVideo)
  if (videos.length === 1) return videos[0].index
  const { indices } = pickChatFiles(files, intent, release)
  const asked = videos.filter(file => indices.has(file.index))
  return asked.length === 1 ? asked[0].index : undefined
}

type Props = {
  readonly target: ChatDownload
  readonly onClose: () => void
  readonly onDownload?: (result: SearchResult) => void
}

/** Opens the player on the requested film or episode of a chat result. */
export default function ChatPlay({ target, onClose, onDownload }: Props) {
  const { t } = useTranslation()
  const { playSingle } = usePlayer()
  const { result, intent } = target
  const [choosing, setChoosing] = useState(false)
  const play = (index: number) => { onClose(); playSingle(result, index) }
  const files = useTorrentFiles(
    result, true,
    { notYet: t('chat.play.notYet'), fallbackFailed: t('chat.play.failed') },
    resolved => {
      const index = videoToPlay(resolved, intent, result.title)
      if (index === undefined) setChoosing(true)
      else play(index)
    },
  )
  if (choosing) {
    return <TorrentContentsModal result={result} onClose={onClose} onPlayFile={(_, index) => play(index)} onDownload={onDownload} />
  }
  const failed = files.error || (files.invalidated ? t('chat.play.failed') : '')
  return (
    <Sheet open onClose={onClose} size="sm" title={t('chat.play.title')} icon={<Play className="w-4 h-4 text-purple-500 flex-shrink-0" aria-hidden />}>
      <p className="text-sm text-text-primary break-words">{result.title}</p>
      {failed
        ? <FilesErrorNotice error={failed} onRetry={files.retry} />
        : (
          <p role="status" className="mt-3 flex items-center gap-2 text-sm text-text-secondary">
            <Loader2 className="w-4 h-4 animate-spin flex-shrink-0" aria-hidden />
            {t('chat.play.opening')}
          </p>
        )}
    </Sheet>
  )
}
