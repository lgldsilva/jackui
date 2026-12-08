import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Save, Columns2, Check, AlertTriangle } from 'lucide-react'
import { localWriteText } from '../../api/client'
import { errMessage } from '../../lib/errMessage'
import { ViewerLoading } from './common'
import { type ViewerKind } from './viewerKind'

const MarkdownViewer = lazy(() => import('./MarkdownViewer'))
const MermaidDiagram = lazy(() => import('./MermaidDiagram'))

export const MAX_EDIT_BYTES = 1536 * 1024 // 1.5 MiB (matches backend cap)

type Props = {
  readonly url: string
  readonly mount: string
  readonly filePath: string
  readonly kind: ViewerKind
  readonly modTime?: string
  readonly onSaved?: (meta: { size: number; modTime: string }) => void
  readonly onDirtyChange?: (dirty: boolean) => void
}

export default function TextEditor({ url, mount, filePath, kind, modTime, onSaved, onDirtyChange }: Props) {
  const { t } = useTranslation()
  const supportsPreview = kind === 'markdown' || kind === 'mermaid'

  const [content, setContent] = useState('')
  const [savedContent, setSavedContent] = useState('')
  const [previewContent, setPreviewContent] = useState('')
  const [splitPreview, setSplitPreview] = useState(supportsPreview)
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [savedNotice, setSavedNotice] = useState(false)
  const modTimeRef = useRef(modTime)

  const dirty = loaded && content !== savedContent

  useEffect(() => {
    onDirtyChange?.(dirty)
  }, [dirty, onDirtyChange])

  useEffect(() => {
    modTimeRef.current = modTime
  }, [modTime])

  // Load initial file content.
  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setLoaded(false)
    setError('')
    fetch(url)
      .then(async (r) => {
        if (!r.ok) throw new Error(`HTTP ${r.status}`)
        const txt = await r.text()
        if (cancelled) return
        setContent(txt)
        setSavedContent(txt)
        setPreviewContent(txt)
        setLoaded(true)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(errMessage(e))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => { cancelled = true }
  }, [url])

  // Debounce live preview updates while typing.
  useEffect(() => {
    if (!splitPreview) return
    const timer = setTimeout(() => setPreviewContent(content), 250)
    return () => clearTimeout(timer)
  }, [content, splitPreview])

  const handleSave = useCallback(async () => {
    if (saving || loading || !loaded || !dirty) return
    setSaving(true)
    setError('')
    try {
      const res = await localWriteText(mount, filePath, content, {
        expectedModTime: modTimeRef.current || undefined,
      })
      modTimeRef.current = res.modTime
      setSavedContent(content)
      setSavedNotice(true)
      setTimeout(() => setSavedNotice(false), 1800)
      onSaved?.({ size: res.size, modTime: res.modTime })
    } catch (e: unknown) {
      setError(errMessage(e))
    } finally {
      setSaving(false)
    }
  }, [saving, loading, loaded, dirty, mount, filePath, content, onSaved])

  // Ctrl/Cmd + S shortcut
  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 's') {
        ev.preventDefault()
        void handleSave()
      }
    }
    globalThis.addEventListener('keydown', onKey)
    return () => globalThis.removeEventListener('keydown', onKey)
  }, [handleSave])

  const handleTabKey = (ev: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (ev.key !== 'Tab') return
    ev.preventDefault()
    const el = ev.currentTarget
    const start = el.selectionStart
    const end = el.selectionEnd
    const next = content.slice(0, start) + '  ' + content.slice(end)
    setContent(next)
    requestAnimationFrame(() => {
      el.selectionStart = el.selectionEnd = start + 2
    })
  }

  if (loading) return <ViewerLoading />

  const lines = content.split('\n').length

  return (
    <div className="flex flex-col h-[70vh] min-h-[420px]">
      {/* Editor bar */}
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 border-b border-default bg-surface-secondary/70 text-xs flex-shrink-0">
        <div className="flex items-center gap-2 text-text-muted">
          <span className="tabular-nums">{t('viewer.line_count', { count: lines })}</span>
          <span>·</span>
          <span className="tabular-nums">{content.length} chars</span>
          {dirty && <span className="text-amber-400 font-medium">● {t('viewer.editor.unsaved')}</span>}
          {savedNotice && (
            <span className="inline-flex items-center gap-1 text-green-400 font-medium">
              <Check className="w-3.5 h-3.5" />
              {t('viewer.editor.saved')}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1.5">
          {supportsPreview && (
            <button
              type="button"
              onClick={() => setSplitPreview((s) => !s)}
              aria-pressed={splitPreview}
              className={`inline-flex items-center gap-1 px-2 py-1 rounded border transition-colors ${
                splitPreview
                  ? 'border-green-500/40 bg-green-500/15 text-green-400'
                  : 'border-default text-text-secondary hover:text-text-primary'
              }`}
            >
              <Columns2 className="w-3.5 h-3.5" />
              {t('viewer.editor.splitPreview')}
            </button>
          )}
          <button
            type="button"
            onClick={() => void handleSave()}
            disabled={saving || !dirty}
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-green-500/20 text-green-400 border border-green-500/40 hover:bg-green-500/30 disabled:opacity-40 font-medium"
          >
            <Save className="w-3.5 h-3.5" />
            {saving ? t('viewer.editor.saving') : t('viewer.editor.save')}
          </button>
        </div>
      </div>

      {error && (
        <div className="px-3 py-2 bg-red-500/10 border-b border-red-500/30 text-xs text-red-400 flex items-center gap-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0" />
          <span className="flex-1">{error}</span>
        </div>
      )}

      {/* Editor + optional live split preview */}
      <div className="flex-1 min-h-0 flex flex-col md:flex-row divide-y md:divide-y-0 md:divide-x divide-default overflow-hidden">
        <textarea
          value={content}
          onChange={(e) => setContent(e.target.value)}
          onKeyDown={handleTabKey}
          spellCheck={false}
          aria-label={t('viewer.editor.ariaLabel')}
          className={`flex-1 min-h-0 w-full resize-none bg-surface p-4 font-mono text-xs text-text-primary leading-relaxed focus:outline-none ${
            splitPreview ? 'md:w-1/2' : ''
          }`}
        />
        {splitPreview && supportsPreview && (
          <div className="flex-1 min-h-0 md:w-1/2 overflow-auto bg-surface-secondary/20">
            <Suspense fallback={<ViewerLoading />}>
              {kind === 'markdown' ? (
                <MarkdownViewer content={previewContent} hideToolbar />
              ) : (
                <MermaidDiagram code={previewContent} standalone />
              )}
            </Suspense>
          </div>
        )}
      </div>
    </div>
  )
}
