import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronRight, ChevronDown, Code, ListTree, Copy, Check } from 'lucide-react'

type Props = {
  readonly content: string
}

function JsonNode({ name, value, depth }: { readonly name?: string; readonly value: unknown; readonly depth: number }) {
  const [open, setOpen] = useState(depth < 2)

  if (value === null || typeof value !== 'object') {
    const color = typeof value === 'string'
      ? 'text-emerald-400'
      : typeof value === 'number'
        ? 'text-amber-400'
        : typeof value === 'boolean'
          ? 'text-purple-400'
          : 'text-text-muted'
    return (
      <div style={{ paddingLeft: `${depth * 14}px` }} className="py-0.5 font-mono text-xs leading-relaxed">
        {name !== undefined && <span className="text-sky-400">&quot;{name}&quot;: </span>}
        <span className={color}>{JSON.stringify(value)}</span>
      </div>
    )
  }

  const isArray = Array.isArray(value)
  const entries = isArray
    ? value.map((v, i) => [String(i), v] as const)
    : Object.entries(value as Record<string, unknown>)

  return (
    <div>
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        style={{ paddingLeft: `${depth * 14}px` }}
        className="w-full flex items-center gap-1 py-0.5 text-left font-mono text-xs hover:bg-surface-tertiary/40 rounded"
      >
        {open ? <ChevronDown className="w-3 h-3 text-text-muted flex-shrink-0" /> : <ChevronRight className="w-3 h-3 text-text-muted flex-shrink-0" />}
        {name !== undefined && <span className="text-sky-400">&quot;{name}&quot;: </span>}
        <span className="text-text-muted">
          {isArray ? `[${entries.length}]` : `{${entries.length}}`}
        </span>
      </button>
      {open && entries.map(([k, v]) => (
        <JsonNode key={k} name={isArray ? undefined : k} value={v} depth={depth + 1} />
      ))}
    </div>
  )
}

export default function JsonViewer({ content }: Props) {
  const { t } = useTranslation()
  const [showRaw, setShowRaw] = useState(false)
  const [copied, setCopied] = useState(false)

  const parsed = useMemo(() => {
    try {
      const data: unknown = JSON.parse(content)
      return { ok: true as const, data, pretty: JSON.stringify(data, null, 2) }
    } catch {
      return { ok: false as const, data: null, pretty: content }
    }
  }, [content])

  const copyPretty = () => {
    void navigator.clipboard?.writeText(parsed.pretty).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      <div className="flex items-center justify-end gap-1.5 px-3 py-1.5 border-b border-default bg-surface-secondary/60 text-xs flex-shrink-0">
        <button
          type="button"
          onClick={copyPretty}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
        >
          {copied ? <Check className="w-3.5 h-3.5 text-green-400" /> : <Copy className="w-3.5 h-3.5" />}
          {t('viewer.copy')}
        </button>
        {parsed.ok && (
          <button
            type="button"
            onClick={() => setShowRaw((r) => !r)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
          >
            {showRaw ? <ListTree className="w-3.5 h-3.5" /> : <Code className="w-3.5 h-3.5" />}
            {showRaw ? t('viewer.tree') : t('viewer.raw')}
          </button>
        )}
      </div>

      {showRaw || !parsed.ok ? (
        <pre className="p-4 text-xs font-mono text-text-primary whitespace-pre-wrap overflow-auto flex-1">{parsed.pretty}</pre>
      ) : (
        <div className="p-4 overflow-auto flex-1">
          <JsonNode value={parsed.data} depth={0} />
        </div>
      )}
    </div>
  )
}
