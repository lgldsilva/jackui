import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FolderPlus, FilePlus } from 'lucide-react'
import { Sheet } from '../Sheet'
import { LocalEntry, localMkdir, localWriteText } from '../../api/client'
import { errMessage } from '../../lib/errMessage'

export type NewEntryMode = 'folder' | 'file' | null

type Props = {
  readonly mode: NewEntryMode
  readonly mount: string
  readonly parentPath: string
  readonly onClose: () => void
  readonly onCreated: (createdFile?: LocalEntry) => void
}

const FILE_PRESETS = [
  { label: 'Markdown (.md)', ext: '.md', content: '# New Document\n\n' },
  { label: 'Mermaid (.mmd)', ext: '.mmd', content: 'flowchart TD\n  A[Start] --> B[End]\n' },
  { label: 'Text (.txt)', ext: '.txt', content: '' },
  { label: 'JSON (.json)', ext: '.json', content: '{\n  \n}\n' },
]

export function NewEntryModal({ mode, mount, parentPath, onClose, onCreated }: Props) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [initialContent, setInitialContent] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (mode) {
      setName('')
      setInitialContent('')
      setError('')
      requestAnimationFrame(() => inputRef.current?.focus())
    }
  }, [mode])

  if (!mode) return null

  const applyPreset = (ext: string, content: string) => {
    const stem = name.trim() ? name.trim().replace(/\.[^.]+$/, '') : 'untitled'
    setName(stem + ext)
    setInitialContent(content)
  }

  const submit = async (ev: React.FormEvent) => {
    ev.preventDefault()
    const trimmed = name.trim()
    if (!trimmed) return
    setBusy(true)
    setError('')
    try {
      if (mode === 'folder') {
        await localMkdir(mount, parentPath, trimmed)
        onCreated()
        onClose()
      } else {
        const relPath = parentPath ? `${parentPath}/${trimmed}` : trimmed
        const res = await localWriteText(mount, relPath, initialContent, { createOnly: true })
        onCreated({
          name: trimmed,
          path: res.path,
          isDir: false,
          size: res.size,
          modTime: res.modTime,
          isPlayable: false,
        })
        onClose()
      }
    } catch (e: unknown) {
      setError(errMessage(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Sheet
      open
      onClose={onClose}
      size="sm"
      title={mode === 'folder' ? t('local.newEntry.folderTitle') : t('local.newEntry.fileTitle')}
    >
      <form onSubmit={submit} className="space-y-4">
        <div className="space-y-1.5">
          <label className="text-xs text-text-muted block">
            {mode === 'folder' ? t('local.newEntry.folderName') : t('local.newEntry.fileName')}
          </label>
          <input
            ref={inputRef}
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={mode === 'folder' ? t('local.newEntry.folderPlaceholder') : t('local.newEntry.filePlaceholder')}
            className="w-full bg-surface-secondary border border-default rounded-lg px-3 py-2 text-sm text-text-primary focus:outline-none focus:border-green-500/50"
          />
        </div>

        {mode === 'file' && (
          <div className="flex flex-wrap gap-1.5">
            {FILE_PRESETS.map((p) => (
              <button
                key={p.ext}
                type="button"
                onClick={() => applyPreset(p.ext, p.content)}
                className="px-2 py-1 rounded-md text-xs border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
              >
                {p.label}
              </button>
            ))}
          </div>
        )}

        {error && <p className="text-xs text-red-400">{error}</p>}

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="px-3 py-1.5 rounded-lg text-sm text-text-secondary hover:bg-surface-tertiary"
          >
            {t('local.close')}
          </button>
          <button
            type="submit"
            disabled={busy || !name.trim()}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm font-medium bg-green-500/20 text-green-400 border border-green-500/40 hover:bg-green-500/30 disabled:opacity-50"
          >
            {mode === 'folder' ? <FolderPlus className="w-4 h-4" /> : <FilePlus className="w-4 h-4" />}
            {t('local.newEntry.create')}
          </button>
        </div>
      </form>
    </Sheet>
  )
}
