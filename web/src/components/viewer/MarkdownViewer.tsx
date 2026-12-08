import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Code, Eye } from 'lucide-react'
import { ViewerLoading } from './common'

const MermaidDiagram = lazy(() => import('./MermaidDiagram'))

type Props = {
  readonly content: string
  readonly hideToolbar?: boolean
}

// MarkdownViewer — renders GFM markdown safely (raw HTML is NOT enabled,
// neutralizing XSS from untrusted files) and intercepts ```mermaid fences.
export default function MarkdownViewer({ content, hideToolbar = false }: Props) {
  const { t } = useTranslation()
  const [showRaw, setShowRaw] = useState(false)

  return (
    <div className="flex flex-col h-full min-h-0">
      {!hideToolbar && (
        <div className="flex items-center justify-end gap-1 px-3 py-1.5 border-b border-default bg-surface-secondary/60 text-xs flex-shrink-0">
          <button
            type="button"
            onClick={() => setShowRaw((r) => !r)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-default text-text-secondary hover:text-text-primary hover:bg-surface-tertiary"
          >
            {showRaw ? <Eye className="w-3.5 h-3.5" /> : <Code className="w-3.5 h-3.5" />}
            {showRaw ? t('viewer.rendered') : t('viewer.raw')}
          </button>
        </div>
      )}

      {showRaw ? (
        <pre className="p-4 text-xs font-mono text-text-primary whitespace-pre-wrap overflow-auto flex-1">
          {content}
        </pre>
      ) : (
        <div className="p-5 overflow-auto flex-1 text-sm text-text-primary leading-relaxed space-y-3 [&_h1]:text-2xl [&_h1]:font-bold [&_h1]:border-b [&_h1]:border-default [&_h1]:pb-1.5 [&_h2]:text-xl [&_h2]:font-semibold [&_h2]:mt-5 [&_h3]:text-base [&_h3]:font-semibold [&_h3]:mt-4 [&_ul]:list-disc [&_ul]:pl-6 [&_ol]:list-decimal [&_ol]:pl-6 [&_blockquote]:border-l-4 [&_blockquote]:border-green-500/40 [&_blockquote]:pl-3 [&_blockquote]:text-text-secondary [&_table]:w-full [&_table]:border-collapse [&_th]:border [&_th]:border-default [&_th]:px-2.5 [&_th]:py-1.5 [&_th]:bg-surface-secondary [&_th]:text-left [&_td]:border [&_td]:border-default [&_td]:px-2.5 [&_td]:py-1.5 [&_a]:text-green-400 [&_a]:underline [&_hr]:border-default">
          <ReactMarkdown
            remarkPlugins={[remarkGfm]}
            components={{
              a({ children, ...rest }) {
                return <a target="_blank" rel="noopener noreferrer" {...rest}>{children}</a>
              },
              code({ className, children, ...rest }) {
                const match = /language-(\w+)/.exec(className || '')
                const text = String(children).replace(/\n$/, '')
                if (match && match[1].toLowerCase() === 'mermaid') {
                  return (
                    <Suspense fallback={<ViewerLoading />}>
                      <MermaidDiagram code={text} />
                    </Suspense>
                  )
                }
                const isBlock = Boolean(match) || text.includes('\n')
                if (!isBlock) {
                  return (
                    <code className="px-1.5 py-0.5 rounded bg-surface-tertiary font-mono text-xs text-green-300" {...rest}>
                      {children}
                    </code>
                  )
                }
                return (
                  <pre className="p-3 rounded-lg bg-surface-secondary border border-default overflow-x-auto text-xs font-mono">
                    <code className={className} {...rest}>{children}</code>
                  </pre>
                )
              },
            }}
          >
            {content}
          </ReactMarkdown>
        </div>
      )}
    </div>
  )
}
