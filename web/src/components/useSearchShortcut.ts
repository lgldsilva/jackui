import { useEffect } from 'react'
import { useNavigate } from 'react-router-dom'
import { usePermissions } from '../auth/permissions'
import { useTvMode } from '../lib/tv/tvMode'

export function canFocusSearch(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey) return false
  const target = event.target instanceof Element ? event.target : document.activeElement
  if (target?.closest('input,textarea,select,[contenteditable],[role="textbox"],[role="menu"],[role="listbox"]')) return false
  return !document.querySelector('[role="dialog"],[role="alertdialog"],dialog[open],[data-player-shell],[data-mini-player]')
}

export function useSearchShortcut(desktop: boolean) {
  const navigate = useNavigate()
  const { can } = usePermissions()
  const { enabled: tv } = useTvMode()
  const enabled = desktop && !tv && can('search')
  useEffect(() => {
    if (!enabled) return
    function onKey(event: KeyboardEvent) {
      if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'k' || !canFocusSearch(event)) return
      event.preventDefault()
      const field = document.querySelector<HTMLInputElement>('input[data-global-search]')
      if (field) {
        field.focus()
        field.select()
      } else navigate('/search')
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [enabled, navigate])
}
