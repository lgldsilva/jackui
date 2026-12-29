// Mounted once in App: while TV mode is on, arrows move focus spatially inside
// the top layer, Back closes that layer (or goes back), and a gamepad drives the
// same pipeline. Renders nothing.

import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { noteGamepadSeen, useTvMode } from '../lib/tv/tvMode'
import { startGamepadLoop, type PadCommand } from '../lib/tv/gamepad'
import { activateFocused, cycleSelect, dispatchArrow, goBack, interpretTvKey, isConfirmedSelect, moveFocus, openFocusedSelect } from '../lib/tv/tvNavigation'
import { adjustVolume, openMenu, switchSection } from '../lib/tv/padActions'
import { notify } from './Toast'

export function handleTvKeyDown(e: KeyboardEvent): void {
  const action = interpretTvKey(e)
  if (action === null) return
  if (action.kind === 'back') {
    e.preventDefault()
    goBack()
    return
  }
  if (action.kind === 'open') {
    // No picker API: leave Enter to the browser's own select handling.
    if (openFocusedSelect()) e.preventDefault()
    return
  }
  if (action.kind === 'cycle') {
    e.preventDefault()
    if (e.target instanceof HTMLSelectElement) cycleSelect(e.target, action.delta)
    return
  }
  // Nothing that way: leave the key alone so the page can still scroll, unless the
  // browser would change the value of a select that acts at once.
  if (moveFocus(action.dir) || isConfirmedSelect(e.target)) e.preventDefault()
}

export function runPadCommand(cmd: PadCommand): void {
  switch (cmd.kind) {
    case 'move': dispatchArrow(cmd.dir); return
    case 'select': activateFocused(); return
    case 'back': goBack(); return
    case 'section': switchSection(cmd.delta); return
    case 'menu': openMenu(); return
    case 'volume': adjustVolume(cmd.delta)
  }
}

export default function TvNavigation() {
  const { enabled } = useTvMode()
  const { t } = useTranslation()

  useEffect(() => {
    // Only the pad that flips Automatic mode on (desktop browser) is confirmed:
    // a discreet, self-dismissing toast that takes no focus.
    const onConnect = () => {
      if (noteGamepadSeen()) notify(t('settings.tvMode.autoEnabledByGamepad'), 'info')
    }
    globalThis.addEventListener('gamepadconnected', onConnect)
    return () => globalThis.removeEventListener('gamepadconnected', onConnect)
  }, [t])

  useEffect(() => {
    if (!enabled) return
    // Bubble phase on document: React's root listener (inside it) runs first, so
    // a widget that handles its own arrows (preventDefault) wins; the player's
    // window listener runs after and is skipped by interpretTvKey.
    document.addEventListener('keydown', handleTvKeyDown)
    const stopPad = startGamepadLoop(runPadCommand)
    return () => {
      document.removeEventListener('keydown', handleTvKeyDown)
      stopPad()
    }
  }, [enabled])

  return null
}
