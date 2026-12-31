import { useTranslation } from 'react-i18next'

export type SessionNoticeKind = 'interrupted' | 'creation' | 'batch' | 'external' | 'drive' | 'link' | 'answered'

const NOTICE_KEYS: Record<SessionNoticeKind, string> = {
  interrupted: 'downloads.modal.interrupted',
  creation: 'downloads.modal.acceptedCreate',
  batch: 'downloads.modal.acceptedBatch',
  external: 'downloads.modal.acceptedExternal',
  drive: 'publication.direct.batchDetached',
  link: 'downloads.modal.acceptedLink',
  answered: 'downloads.modal.changedAfterAnswer',
}

// Shown when the account or the incognito mode changed under an open download
// modal. Before the send it belongs to the previous opening and must be
// reloaded; after the server accepted it the request may keep running.
export function InterruptedNotice({ onReload, kind = 'interrupted' }: {
  readonly onReload: () => void
  readonly kind?: SessionNoticeKind
}) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="text-xs text-amber-400 bg-amber-500/10 border border-amber-500/20 rounded px-2 py-1.5 flex items-center justify-between gap-2">
      <span>{t(NOTICE_KEYS[kind])}</span>
      <button type="button" onClick={onReload} className="underline flex-shrink-0 min-h-[32px]">
        {t('downloads.modal.reload')}
      </button>
    </div>
  )
}
