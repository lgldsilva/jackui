import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Code, Eye, ShieldCheck } from 'lucide-react'

type Props = {
  readonly content: string
  readonly title: string
}

// HtmlSandboxViewer — renders untrusted HTML inside <iframe sandbox=""> with
// zero script execution and zero same-origin access, plus a toggle to view raw source.
export default function HtmlSandboxViewer({ content, title }: Props) {
  const { t } = useTranslation()
  const [showRaw, setShowRaw] = useState(false)

  return (
    <div className="flex flex-col h-full min-h-[55vh]">
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 border-b border-default bg-surface-secondary/60 text-xs flex-shrink-0">
        <span className="inline-flex items-center gap-1 text-text-muted">
          <ShieldCheck className="w-3.5 h-3.5 text-green-400" />
          {t('viewer.sandboxed_html')}
        </span>
        <button
          type="button"
          onClick={() => setShowRaw((r) => !r)}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
        >
          {showRaw ? <Eye className="w-3.5 h-3.5" /> : <Code className="w-3.5 h-3.5" />}
          {showRaw ? t('viewer.rendered') : t('viewer.raw')}
        </button>
      </div>

      {showRaw ? (
        <pre className="p-4 text-xs font-mono text-text-primary whitespace-pre-wrap overflow-auto flex-1">{content}</pre>
      ) : (
        <iframe
          title={title}
          sandbox=""
          srcDoc={content}
          className="w-full flex-1 min-h-[55vh] bg-white border-0"
        />
      )}
    </div>
  )
}
