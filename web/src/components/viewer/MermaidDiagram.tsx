import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Code, Eye, ZoomIn, ZoomOut, RotateCcw } from 'lucide-react'
import { ViewerError, ViewerLoading } from './common'

type Props = {
  readonly code: string
  readonly standalone?: boolean
}

function isDarkTheme(): boolean {
  if (typeof document === 'undefined') return true
  return document.documentElement.classList.contains('dark')
}

// MermaidDiagram — renders a Mermaid diagram with securityLevel:'strict' so
// untrusted files cannot execute scripts or click handlers. Supports zoom and
// toggling back to raw Mermaid source.
export default function MermaidDiagram({ code, standalone = false }: Props) {
  const { t } = useTranslation()
  const reactId = useId().replace(/[^a-zA-Z0-9_-]/g, '')
  const [svg, setSvg] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [showRaw, setShowRaw] = useState(false)
  const [zoom, setZoom] = useState(1)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    import('mermaid')
      .then(async (mod) => {
        const mermaid = mod.default
        mermaid.initialize({
          startOnLoad: false,
          securityLevel: 'strict',
          theme: isDarkTheme() ? 'dark' : 'default',
        })
        const { svg: rendered } = await mermaid.render(`mmd-${reactId}-${Date.now()}`, code.trim())
        if (!cancelled) setSvg(rendered)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : t('viewer.mermaid_error'))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => { cancelled = true }
  }, [code, reactId, t])

  return (
    <div className={`flex flex-col ${standalone ? 'h-full min-h-[50vh]' : 'my-3 rounded-xl border border-default bg-surface-secondary/50 overflow-hidden'}`}>
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 border-b border-default bg-surface-secondary/70 text-xs">
        <span className="font-mono text-text-muted">mermaid</span>
        <div className="flex items-center gap-1">
          {!showRaw && (
            <>
              <button type="button" onClick={() => setZoom((z) => Math.max(0.5, +(z - 0.25).toFixed(2)))} title={t('viewer.zoom_out')} className="p-1 rounded hover:bg-surface-tertiary text-text-secondary">
                <ZoomOut className="w-3.5 h-3.5" />
              </button>
              <span className="tabular-nums text-[11px] text-text-muted w-9 text-center">{Math.round(zoom * 100)}%</span>
              <button type="button" onClick={() => setZoom((z) => Math.min(3, +(z + 0.25).toFixed(2)))} title={t('viewer.zoom_in')} className="p-1 rounded hover:bg-surface-tertiary text-text-secondary">
                <ZoomIn className="w-3.5 h-3.5" />
              </button>
              <button type="button" onClick={() => setZoom(1)} title={t('viewer.zoom_reset')} className="p-1 rounded hover:bg-surface-tertiary text-text-secondary">
                <RotateCcw className="w-3.5 h-3.5" />
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => setShowRaw((r) => !r)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
          >
            {showRaw ? <Eye className="w-3.5 h-3.5" /> : <Code className="w-3.5 h-3.5" />}
            {showRaw ? t('viewer.rendered') : t('viewer.raw')}
          </button>
        </div>
      </div>

      {showRaw ? (
        <pre className="p-4 text-xs font-mono text-text-primary whitespace-pre-wrap overflow-auto flex-1">{code}</pre>
      ) : (
        <div className="p-2 overflow-auto flex-1 flex items-center justify-center">
          {loading && <ViewerLoading />}
          {!loading && error && <ViewerError message={error} />}
          {!loading && !error && svg && (
            <iframe
              title="Mermaid diagram"
              sandbox=""
              srcDoc={`<!doctype html><html><body style="margin:0;padding:12px;display:flex;justify-content:center;background:transparent;"><div style="transform:scale(${zoom});transform-origin:top center;">${svg}</div></body></html>`}
              className={`w-full border-0 bg-transparent ${standalone ? 'min-h-[55vh] flex-1' : 'min-h-[300px]'}`}
            />
          )}
        </div>
      )}
    </div>
  )
}
