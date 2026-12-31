import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { FolderOpen, Search, AlertTriangle } from 'lucide-react'
import type { ChatIntent } from '../../api/chat'
import type { ManagerFile } from '../downloads/manager/filesApi'
import { formatBytes } from '../../lib/format'
import { LIBRARY_DISPLAY_STEP } from '../../lib/chat'

type ChatLibraryCardProps = {
  readonly intent: ChatIntent
  readonly items: ManagerFile[]
  readonly maybe: ManagerFile[]
  readonly partial: boolean
  readonly onSearchSources: (intent: ChatIntent) => void
}

const ORIGIN_KEYS: Readonly<Record<ManagerFile['kind'], string>> = {
  local: 'chat.library.origin.local',
  stream: 'chat.library.origin.stream',
  drive: 'chat.library.origin.drive',
}

function formatStatusLabel(status: string, t: (key: string) => string): string {
  const map: Readonly<Record<string, string>> = {
    completed: 'manager.completed',
    complete: 'manager.completed',
    seeding: 'manager.seeding',
    downloading: 'manager.downloading',
    uploading: 'manager.uploading',
    paused: 'manager.paused',
    stopped: 'manager.paused',
    queued: 'manager.queued',
    moving: 'manager.moving',
    checking: 'manager.checking',
    failed: 'manager.failed',
    error: 'manager.failed',
    archived: 'manager.archived',
  }
  const key = map[status.toLowerCase()]
  return key ? t(key) : status
}

export default function ChatLibraryCard({
  intent,
  items,
  maybe,
  partial,
  onSearchSources,
}: ChatLibraryCardProps) {
  const { t } = useTranslation()
  const title = intent.title
  const any = items.length + maybe.length > 0

  return (
    <div className="card space-y-3">
      {!any && (
        <p className="text-sm font-medium text-text-primary">{t('chat.library.empty', { title })}</p>
      )}
      {partial && <PartialNotice />}
      {items.length > 0 && (
        <FileList heading={t('chat.library.heading', { title, count: items.length })} items={items} />
      )}
      {maybe.length > 0 && (
        <FileList heading={t('chat.library.maybe', { title, count: maybe.length })} items={maybe} />
      )}
      {items.length === 0 && (
        <button
          type="button"
          onClick={() => onSearchSources(intent)}
          className="btn-secondary min-h-[44px] inline-flex items-center gap-2 text-sm"
        >
          <Search className="w-4 h-4" aria-hidden />
          {t('chat.library.searchSources')}
        </button>
      )}
    </div>
  )
}

function FileList({ heading, items }: { readonly heading: string; readonly items: ManagerFile[] }) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(LIBRARY_DISPLAY_STEP)
  const shown = items.slice(0, visible)
  const remaining = items.length - shown.length
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-text-primary">{heading}</h3>
        <Link
          to="/downloads"
          className="text-xs font-medium text-[var(--accent)] hover:underline inline-flex items-center gap-1 min-h-[36px]"
        >
          <FolderOpen className="w-3.5 h-3.5" aria-hidden />
          {t('chat.library.openDownloads')}
        </Link>
      </div>
      <ul className="divide-y divide-default">
        {shown.map((item) => (
          <li key={item.id} className="py-2.5 flex flex-col gap-1.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="min-w-0">
              <p className="text-sm text-text-primary break-words">{item.name}</p>
              <div className="flex flex-wrap items-center gap-1.5 mt-1 text-xs text-text-secondary">
                <span>{formatBytes(item.size)}</span>
                <span className="px-1.5 py-0.5 rounded bg-surface-tertiary text-text-primary">
                  {t(ORIGIN_KEYS[item.kind])}
                </span>
                <span className="px-1.5 py-0.5 rounded border border-default text-text-secondary">
                  {formatStatusLabel(item.status, t)}
                </span>
              </div>
            </div>
            <Link
              to="/downloads"
              className="btn-secondary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5 whitespace-nowrap self-start sm:self-center"
            >
              <FolderOpen className="w-3.5 h-3.5" aria-hidden />
              {t('chat.library.openDownloads')}
            </Link>
          </li>
        ))}
      </ul>
      {remaining > 0 && (
        <button
          type="button"
          onClick={() => setVisible((v) => v + LIBRARY_DISPLAY_STEP)}
          className="btn-secondary min-h-[44px] w-full text-sm"
        >
          {t('chat.library.showMore', { count: Math.min(remaining, LIBRARY_DISPLAY_STEP) })}
        </button>
      )}
    </section>
  )
}

function PartialNotice() {
  const { t } = useTranslation()
  return (
    <p className="flex items-start gap-2 text-xs rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300 px-3 py-2">
      <AlertTriangle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
      <span>{t('chat.library.partial')}</span>
    </p>
  )
}
