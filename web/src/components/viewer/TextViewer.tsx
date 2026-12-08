import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Copy, Check, WrapText } from 'lucide-react'
import { decodeText } from './cp437'
import { detectViewerKind, isNfoLike, type ViewerKind } from './viewerKind'
import { ViewerLoading, ViewerError } from './common'

export const TEXT_CAP_BYTES = 512 * 1024 // 512 KiB — beyond this, truncate + download link

const MarkdownViewer = lazy(() => import('./MarkdownViewer'))
const MermaidDiagram = lazy(() => import('./MermaidDiagram'))
const CsvViewer = lazy(() => import('./CsvViewer'))
const JsonViewer = lazy(() => import('./JsonViewer'))
const HtmlSandboxViewer = lazy(() => import('./HtmlSandboxViewer'))

type TextViewerProps = {
  readonly url: string
  readonly filePath: string
  readonly fileSize: number
  readonly kind?: ViewerKind
}

function extOf(path: string): string {
  const base = path.toLowerCase().split('/').at(-1) ?? ''
  const i = base.lastIndexOf('.')
  return i > 0 ? base.slice(i + 1) : ''
}

function CodeBlock({ text, ext, nfo }: { readonly text: string; readonly ext: string; readonly nfo: boolean }) {
  const { t } = useTranslation()
  const [wrap, setWrap] = useState(!nfo)
  const [copied, setCopied] = useState(false)
  const [highlighted, setHighlighted] = useState<string | null>(null)

  useEffect(() => {
    if (nfo || !ext || text.length > 150_000) {
      setHighlighted(null)
      return
    }
    let cancelled = false
    import('highlight.js')
      .then((mod) => {
        if (cancelled) return
        const hljs = mod.default
        const res = hljs.getLanguage(ext)
          ? hljs.highlight(text, { language: ext })
          : hljs.highlightAuto(text)
        setHighlighted(res.value)
      })
      .catch(() => {
        if (!cancelled) setHighlighted(null)
      })
    return () => { cancelled = true }
  }, [text, ext, nfo])

  const lineCount = useMemo(() => text.split('\n').length, [text])

  const handleCopy = () => {
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 border-b border-default bg-surface-secondary/60 text-xs flex-shrink-0">
        <span className="text-text-muted tabular-nums">{t('viewer.line_count', { count: lineCount })}</span>
        <div className="flex items-center gap-1.5">
          {!nfo && (
            <button
              type="button"
              onClick={() => setWrap((w) => !w)}
              aria-pressed={wrap}
              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded border text-xs transition-colors ${
                wrap
                  ? 'border-green-500/40 bg-green-500/15 text-green-400'
                  : 'border-default text-text-secondary hover:text-text-primary'
              }`}
            >
              <WrapText className="w-3.5 h-3.5" />
              {t('viewer.wrap')}
            </button>
          )}
          <button
            type="button"
            onClick={handleCopy}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
          >
            {copied ? <Check className="w-3.5 h-3.5 text-green-400" /> : <Copy className="w-3.5 h-3.5" />}
            {t('viewer.copy')}
          </button>
        </div>
      </div>

      <div className="flex-1 overflow-auto">
        {highlighted ? (
          <pre className={`text-xs font-mono p-4 text-text-primary [&_span.hljs-keyword]:text-purple-400 [&_span.hljs-string]:text-emerald-400 [&_span.hljs-number]:text-amber-400 [&_span.hljs-comment]:text-text-muted [&_span.hljs-title]:text-sky-400 [&_span.hljs-attr]:text-sky-300 ${wrap ? 'whitespace-pre-wrap break-words' : 'whitespace-pre'}`}>
            {/* highlight.js escapes HTML entities before wrapping tokens in <span class="hljs-*"> */}
            <code dangerouslySetInnerHTML={{ __html: highlighted }} />
          </pre>
        ) : (
          <pre className={`text-xs text-text-primary font-mono p-4 break-words ${nfo ? 'whitespace-pre leading-[1.15]' : wrap ? 'whitespace-pre-wrap' : 'whitespace-pre'}`}>
            {text}
          </pre>
        )}
      </div>
    </div>
  )
}

function RichTextBody({ resolvedKind, text, ext, filePath }: {
  readonly resolvedKind: ViewerKind
  readonly text: string
  readonly ext: string
  readonly filePath: string
}) {
  switch (resolvedKind) {
    case 'markdown':
      return <MarkdownViewer content={text} />
    case 'mermaid':
      return <MermaidDiagram code={text} standalone />
    case 'csv':
      return <CsvViewer content={text} delimiter={ext === 'tsv' ? '\t' : ','} />
    case 'json':
      return <JsonViewer content={text} />
    case 'html':
      return <HtmlSandboxViewer content={text} title={filePath} />
    default:
      return <CodeBlock text={text} ext={resolvedKind === 'code' ? ext : ''} nfo={isNfoLike(filePath)} />
  }
}

// TextViewer — fetches up to TEXT_CAP_BYTES via Range and routes to the
// appropriate rich text renderer (Markdown+Mermaid, Mermaid, CSV/TSV, JSON,
// sandboxed HTML, syntax-highlighted code, or plain text/CP437 NFO).
export default function TextViewer({ url, filePath, fileSize, kind }: TextViewerProps) {
  const { t } = useTranslation()
  const [text, setText] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  const resolvedKind = kind ?? detectViewerKind(filePath)
  const ext = extOf(filePath)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    setText(null)
    fetch(url, { headers: { Range: `bytes=0-${TEXT_CAP_BYTES - 1}` } })
      .then(async (r) => {
        if (!r.ok && r.status !== 206) throw new Error(`HTTP ${r.status}`)
        const buf = await r.arrayBuffer()
        if (cancelled) return
        setText(decodeText(buf, isNfoLike(filePath)))
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : t('viewer.load_failed'))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => { cancelled = true }
  }, [url, filePath, t])

  const truncated = fileSize > TEXT_CAP_BYTES

  return (
    <div className="h-full min-h-[50vh] max-h-[75vh] flex flex-col overflow-hidden">
      {loading && <ViewerLoading />}
      {error && <ViewerError message={error} />}
      {text !== null && (
        <>
          <div className="flex-1 min-h-0 overflow-hidden flex flex-col">
            <Suspense fallback={<ViewerLoading />}>
              <RichTextBody resolvedKind={resolvedKind} text={text} ext={ext} filePath={filePath} />
            </Suspense>
          </div>
          {truncated && (
            <div className="px-4 py-2 border-t border-default text-xs text-yellow-400 italic flex-shrink-0">
              {t('viewer.text_truncated', { kb: (TEXT_CAP_BYTES / 1024).toFixed(0) })}
            </div>
          )}
        </>
      )}
    </div>
  )
}
