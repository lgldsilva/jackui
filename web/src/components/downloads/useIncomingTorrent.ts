import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useToast } from '../Toast'
import type { SearchResult } from '../../api/client'
import { MAX_INCOMING_SOURCES, parseIncomingText } from '../../lib/incomingTorrent'
import { isDialogOpen, isEditable, takeIncoming, usePendingIncoming, useWhenNoDialog } from '../../lib/incomingQueue'
import { useDownloadDragDrop } from './useDownloadDragDrop'

export type AddRequest = { readonly files: File[] | null; readonly text: string }

// The player renders outside the routed page; its mini bar is not a dialog.
function outsidePage(target: EventTarget | null): boolean {
  const root = document.getElementById('route-root')
  return root !== null && target instanceof Element && target !== document.body && !root.contains(target)
}

// useIncomingTorrent is the one door for torrents entering the Downloads page:
// the Add button, paste, drag & drop and queued magnet: links. All of them end
// in a dialog the user confirms. `allowed` mirrors the Add button's gate.
export function useIncomingTorrent({ allowed, setLoading, setDownloadTarget }: {
  readonly allowed: boolean
  readonly setLoading: (v: boolean) => void
  readonly setDownloadTarget: (r: SearchResult) => void
}) {
  const { t } = useTranslation()
  const { notify } = useToast()
  const [adding, setAdding] = useState<AddRequest | null>(null)
  const openAdd = (files: File[] | null = null, sources: readonly string[] = []) =>
    setAdding({ files, text: sources.join('\n') })

  const pending = usePendingIncoming()
  useWhenNoDialog(allowed && pending.length > 0, () => {
    const taken = takeIncoming()
    if (taken.length > 0) openAdd(null, taken)
  })

  useEffect(() => {
    if (!allowed) return
    const onPaste = (e: ClipboardEvent) => {
      if (e.defaultPrevented || isEditable(e.target) || outsidePage(e.target) || isDialogOpen()) return
      const { sources, truncated } = parseIncomingText(e.clipboardData?.getData('text/plain') ?? '')
      if (sources.length === 0) return
      e.preventDefault()
      if (truncated) notify(t('incoming.truncated', { max: MAX_INCOMING_SOURCES }), 'error')
      openAdd(null, sources)
    }
    document.addEventListener('paste', onPaste)
    return () => document.removeEventListener('paste', onPaste)
  }, [allowed, notify, t])

  const drag = useDownloadDragDrop({ allowed, setLoading, setDownloadTarget, openAdd })
  return { adding, openAdd, closeAdd: () => setAdding(null), ...drag }
}
