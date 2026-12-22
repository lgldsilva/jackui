import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadPriority } from '../../../api/client'
import { panels, type Panel } from './Details'
import type { Content, Row } from './queue'

export type Menu = { id: string; x: number; y: number }

/** Context-menu priority for the ACTIVE row of the grouped queue. */
export function menuPriority(c: Content, visible: readonly Row[], menu: Menu | undefined, readonly: boolean) {
  if (readonly || !menu) return undefined
  return priorityAction(c, visible.find(r => r.id === menu.id))
}

function priorityAction(c: Content, r: Row | undefined) {
  if (!r || r.nodes || !['downloading','queued','paused'].includes(r.state)) return
  if (r.files.length === 1 && r.files[0].status !== 'completed') return (v: DownloadPriority) => c.onSetPriority(r.files[0].id,v)
  if (r.files.length === 0) return (v: DownloadPriority) => c.onTorrentPriority(r.hash,v)
}

export function ManagerMenu({ menu, open, close, priority }: Readonly<{
  menu: Menu; open: (p: Panel) => void; close: () => void; priority?: (p: DownloadPriority) => void
}>) {
  const { t } = useTranslation()
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return <dialog ref={ref} onCancel={close} className="dm-context">
    <button className="dm-overlay" aria-label={t('manager.close')} onClick={close}/>
    <div className="dm-menu" style={{left:Math.max(0,Math.min(menu.x, innerWidth-204)),top:Math.max(0,Math.min(menu.y,innerHeight-(priority ? 330 : 184)))}}>
      {panels.map(p => <button key={p} onClick={() => open(p)}>{t(`manager.${p}`)}</button>)}
      {priority && <div className="border-t border-default">
        <p className="px-2 pt-2 text-xs text-text-muted">{t('downloads.page.priority')}</p>
        {(['low','normal','high'] as const).map(v => <button key={v} onClick={() => { close(); priority(v) }}>
          {t('downloads.page.priority'+v[0].toUpperCase()+v.slice(1))}
        </button>)}
      </div>}
    </div>
  </dialog>
}
