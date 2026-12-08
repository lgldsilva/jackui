import { useState } from 'react'
import {
  Folder,
  FileVideo,
  FileAudio,
  FileImage,
  FileText,
  FileArchive,
  File as FileIcon,
} from 'lucide-react'
import { LocalEntry, localThumbURL } from '../../api/client'
import { isVideo, isAudio, isImage, isThumbableImage, isDocument, isArchive } from './entryFormat'
import { SafeImg } from './SafeImg'

type Props = {
  readonly entry: LocalEntry
  readonly mount: string
  readonly compact?: boolean
}

export function EntryIcon({ entry, mount, compact = false }: Props) {
  const [thumbFailed, setThumbFailed] = useState(false)
  const iconCls = compact ? 'w-4 h-4 flex-shrink-0' : 'w-5 h-5 flex-shrink-0'

  if (entry.isDir) return <Folder className={`${iconCls} text-blue-400`} />

  if (isVideo(entry.name)) {
    if (thumbFailed || compact) return <FileVideo className={`${iconCls} text-purple-400`} />
    return (
      <SafeImg
        src={localThumbURL(mount, entry.path, 160)}
        alt=""
        loading="lazy"
        onError={() => setThumbFailed(true)}
        className="w-14 h-8 object-cover rounded bg-surface border border-default flex-shrink-0"
      />
    )
  }

  if (isImage(entry.name)) {
    if (thumbFailed || compact || !isThumbableImage(entry.name)) {
      return <FileImage className={`${iconCls} text-emerald-400`} />
    }
    return (
      <SafeImg
        src={localThumbURL(mount, entry.path, 160)}
        alt=""
        loading="lazy"
        onError={() => setThumbFailed(true)}
        className="w-10 h-8 object-cover rounded bg-surface border border-default flex-shrink-0"
      />
    )
  }

  if (isAudio(entry.name)) return <FileAudio className={`${iconCls} text-pink-400`} />
  if (isArchive(entry.name)) return <FileArchive className={`${iconCls} text-amber-400`} />
  if (isDocument(entry.name)) return <FileText className={`${iconCls} text-sky-400`} />
  return <FileIcon className={`${iconCls} text-text-secondary`} />
}
