import { createContext, ReactNode, useContext, useEffect, useMemo, useState } from 'react'
import { CheckCircle2, AlertCircle, Info, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { errMessage } from '../lib/errMessage'

export type ToastKind = 'info' | 'success' | 'error'

type Toast = {
  readonly id: number
  readonly message: string
  readonly kind: ToastKind
  // How many times this message was raised while it was on screen.
  readonly count: number
}

// Module-level store (pub/sub) so notify()/notifyError() also work
// OUTSIDE React components — several error alerts live in pure helpers
// (ResultCard etc.) that can't use hooks. ToastProvider merely subscribes
// to this store and renders the stack; useToast() returns the same functions.
type Listener = (toasts: readonly Toast[]) => void

const AUTO_DISMISS_MS = 4000
// A failing loop (poll, retry) must not be able to pave the corner of the
// screen: identical live toasts collapse into one and the stack is bounded.
const MAX_VISIBLE = 3

let toasts: Toast[] = []
let nextId = 1
const listeners = new Set<Listener>()

function emit() {
  for (const l of listeners) l(toasts)
}

export function dismissToast(id: number): void {
  toasts = toasts.filter(t => t.id !== id)
  emit()
}

export function notify(message: string, kind: ToastKind = 'info'): number {
  const live = toasts.find(t => t.message === message && t.kind === kind)
  if (live) {
    toasts = toasts.map(t => (t === live ? { ...t, count: t.count + 1 } : t))
    emit()
    return live.id
  }
  const id = nextId++
  toasts = [...toasts, { id, message, kind, count: 1 }].slice(-MAX_VISIBLE)
  emit()
  return id
}

export function notifyError(err: unknown): number {
  return notify(errMessage(err), 'error')
}

type ToastApi = { readonly notify: typeof notify; readonly notifyError: typeof notifyError }

const ToastContext = createContext<ToastApi>({ notify, notifyError })

const KIND_META: Record<ToastKind, { readonly icon: ReactNode; readonly border: string; readonly iconCls: string }> = {
  success: {
    icon: <CheckCircle2 className="w-4 h-4 flex-shrink-0" />,
    border: 'border-green-500/40',
    iconCls: 'text-green-600 dark:text-green-400',
  },
  error: {
    icon: <AlertCircle className="w-4 h-4 flex-shrink-0" />,
    border: 'border-red-500/40',
    iconCls: 'text-red-600 dark:text-red-400',
  },
  info: {
    icon: <Info className="w-4 h-4 flex-shrink-0" />,
    border: 'border-blue-500/40',
    iconCls: 'text-blue-600 dark:text-blue-400',
  },
}

function ToastItem({ toast }: { readonly toast: Toast }) {
  const { t } = useTranslation()
  useEffect(() => {
    const h = setTimeout(() => dismissToast(toast.id), AUTO_DISMISS_MS)
    return () => clearTimeout(h)
    // count is a dep on purpose: a repeat restarts the auto-dismiss timer.
  }, [toast.id, toast.count])

  const meta = KIND_META[toast.kind]
  return (
    <div
      className={`pointer-events-auto flex items-start gap-2 rounded-lg border px-3 py-2.5 text-sm shadow-lg bg-surface-secondary text-text-primary ${meta.border}`}
    >
      <span className={meta.iconCls}>{meta.icon}</span>
      <span className="flex-1 min-w-0 break-words leading-snug">{toast.message}</span>
      {toast.count > 1 && (
        <span className="flex-shrink-0 text-xs tabular-nums text-text-muted">{t('misc.repeatCount', { n: toast.count })}</span>
      )}
      <button
        onClick={() => dismissToast(toast.id)}
        aria-label={t('misc.close')}
        className="flex-shrink-0 text-text-muted hover:text-text-primary transition-colors"
      >
        <X className="w-3.5 h-3.5" />
      </button>
    </div>
  )
}

function ToastViewport({ items }: { readonly items: readonly Toast[] }) {
  return (
    <div
      role="status"
      aria-live="polite"
      data-tv-skip
      aria-atomic="false"
      className="fixed bottom-[calc(1rem+var(--tab-bar-h,0px))] right-4 z-[100] flex flex-col gap-2 w-80 max-w-[calc(100vw-2rem)] pointer-events-none"
    >
      {items.map(t => <ToastItem key={t.id} toast={t} />)}
    </div>
  )
}

/**
 * Replaces the native `alert()` with stacked toasts in the corner, accessible
 * (role="status" + aria-live) and with auto-dismiss (~4s). Identical live toasts
 * collapse into one (×N) and at most 3 show at once. Wraps the app once;
 * notify()/notifyError() can be called via useToast() or imported directly.
 */
export function ToastProvider({ children }: { readonly children: ReactNode }) {
  const [items, setItems] = useState<readonly Toast[]>(toasts)

  useEffect(() => {
    listeners.add(setItems)
    setItems(toasts)
    return () => { listeners.delete(setItems) }
  }, [])

  const api = useMemo<ToastApi>(() => ({ notify, notifyError }), [])

  return (
    <ToastContext.Provider value={api}>
      {children}
      <ToastViewport items={items} />
    </ToastContext.Provider>
  )
}

export function useToast(): ToastApi {
  return useContext(ToastContext)
}
