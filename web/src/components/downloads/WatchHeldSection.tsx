import { useCallback, useEffect, useRef, useState } from 'react'
import axios from 'axios'
import { useTranslation } from 'react-i18next'
import { FolderInput, Play, Trash2 } from 'lucide-react'
import { useConfirm } from '../ConfirmDialog'
import { useToast } from '../Toast'
import { discardWatchHeld, listWatchHeld, startWatchHeld, type WatchHeldItem } from '../../api/watch'
import { formatBytes } from '../../lib/format'
import { heldWhere, holdKey, markStarting, uploadDays, withoutItem } from '../../lib/watchHeld'

const POLL_MS = 15_000

/**
 * Drive drops from the watch folder that wait for their owner (_paused /
 * _review): "Start" publishes one, "Discard" drops it. Hidden when there is
 * nothing held or the server has no watch folder.
 */
export function WatchHeldSection({ isGuest }: { readonly isGuest: boolean }) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const { notifyError } = useToast()
  const [items, setItems] = useState<WatchHeldItem[]>([])
  const [busy, setBusy] = useState<number | null>(null)
  // absent: this server has no watch folder (404) — stop asking.
  const absent = useRef(false)

  const load = useCallback(async () => {
    if (absent.current || document.hidden) return
    try {
      setItems(await listWatchHeld())
    } catch (err) {
      if (axios.isAxiosError(err) && err.response?.status === 404) absent.current = true
      setItems([]) // no watch folder (or offline): nothing to show
    }
  }, [])

  useEffect(() => {
    void load()
    const id = globalThis.setInterval(() => void load(), POLL_MS)
    const onVisible = () => void load()
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      globalThis.clearInterval(id)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [load])

  const start = async (item: WatchHeldItem) => {
    setBusy(item.id)
    try {
      await startWatchHeld(item.id)
      setItems((cur) => markStarting(cur, item.id))
    } catch (err) {
      notifyError(err)
      await load()
    } finally {
      setBusy(null)
    }
  }

  const discard = async (item: WatchHeldItem) => {
    const ok = await confirm({
      title: t('downloads.watchHeld.discardTitle'),
      message: t(item.starting ? 'downloads.watchHeld.discardStartingMessage' : 'downloads.watchHeld.discardMessage', { name: item.name }),
      confirmLabel: t('downloads.watchHeld.discard'),
      destructive: true,
    })
    if (!ok) return
    setBusy(item.id)
    try {
      await discardWatchHeld(item.id)
      setItems((cur) => withoutItem(cur, item.id))
    } catch (err) {
      notifyError(err)
      await load()
    } finally {
      setBusy(null)
    }
  }

  if (items.length === 0) return null
  return (
    <section aria-labelledby="watch-held-title" className="rounded-xl border border-amber-500/40 bg-amber-500/5 p-4 flex flex-col gap-3">
      <h2 id="watch-held-title" className="flex items-center gap-2 text-sm font-semibold text-text-primary">
        <FolderInput className="w-4 h-4 text-amber-600 dark:text-amber-400" aria-hidden />
        {t('downloads.watchHeld.title', { count: items.length })}
      </h2>
      <ul className="flex flex-col gap-2">
        {items.map((item) => (
          <li key={item.id} className="flex flex-wrap items-center gap-3 rounded-lg bg-surface-elevated px-3 py-2">
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-medium text-text-primary" title={item.name}>{item.name}</p>
              <p className="text-xs text-text-muted">
                {[
                  t(holdKey(item)),
                  heldWhere(item),
                  item.size > 0 ? formatBytes(item.size) : '',
                  t('downloads.watchHeld.files', { count: item.files }),
                  uploadDays(item.size) > 0 ? t('downloads.watchHeld.days', { count: uploadDays(item.size) }) : '',
                  item.seed ? t('downloads.watchHeld.seed') : '',
                ].filter(Boolean).join(' · ')}
              </p>
            </div>
            {!isGuest && (
              <div className="flex gap-2">
                {!item.starting && <button
                  type="button"
                  disabled={busy === item.id}
                  onClick={() => void start(item)}
                  aria-label={t('downloads.watchHeld.startAria', { name: item.name })}
                  className="inline-flex items-center gap-1 rounded-md bg-cyan-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-cyan-500 disabled:opacity-50"
                >
                  <Play className="w-3.5 h-3.5" aria-hidden />
                  {t('downloads.watchHeld.start')}
                </button>}
                <button
                  type="button"
                  disabled={busy === item.id}
                  onClick={() => void discard(item)}
                  aria-label={t('downloads.watchHeld.discardAria', { name: item.name })}
                  className="inline-flex items-center gap-1 rounded-md border border-border px-3 py-1.5 text-xs text-text-secondary hover:text-red-600 disabled:opacity-50"
                >
                  <Trash2 className="w-3.5 h-3.5" aria-hidden />
                  {t('downloads.watchHeld.discard')}
                </button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}
