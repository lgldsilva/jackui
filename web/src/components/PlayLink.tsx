import { createPortal } from 'react-dom'
import { useRef, useState, type CSSProperties, type MouseEvent, type ReactNode, type TouchEvent } from 'react'
import { anchorNavProps } from '../lib/cardNav'
import { useLongPress, type LongPressHandlers } from '../lib/useLongPress'
import { PlayOpenSheet } from './PlayOpenSheet'

type PlayLinkProps = {
  /** Player deep-link (playHref). */
  readonly href: string
  /** In-app play for a plain left-click / tap. */
  readonly onPlay: () => void
  readonly children: ReactNode
  readonly className?: string
  readonly title?: string
  readonly 'aria-label'?: string
  readonly style?: CSSProperties
  /** Keep clicks from reaching a clickable parent (e.g. a card). */
  readonly stopPropagation?: boolean
  /** A parent that owns the long-press (its own action menu, which should then
   *  offer "open in new tab") passes its handlers here; they replace the
   *  built-in "here / new tab" chooser. */
  readonly longPress?: LongPressHandlers
  /** Title shown in the chooser sheet. */
  readonly chooserTitle?: string
}

// PlayLink is the Play control as a REAL <a href> to the player deep-link, so the
// browser's own right-click menu ("Open link in new tab"), middle-click,
// ctrl/cmd-click and drag-to-tab-bar all work. A plain left-click plays in-app.
// On touch, a long-press opens PlayOpenSheet instead of the OS link callout
// (inconsistent across platforms and absent in an installed PWA).
const swallow = (e: { stopPropagation: () => void }) => e.stopPropagation()

export function PlayLink({
  href, onPlay, children, className, title, style,
  stopPropagation = false, longPress, chooserTitle, ...aria
}: PlayLinkProps) {
  const [chooserOpen, setChooserOpen] = useState(false)
  const touchingRef = useRef(false)
  const longPressedRef = useRef(false)
  const touchChooser = !longPress
  const own = useLongPress(() => { longPressedRef.current = true; setChooserOpen(true) }, { enabled: touchChooser, contextMenu: false })
  const lp = longPress ?? own
  const nav = anchorNavProps(onPlay)
  const stop = (e: MouseEvent) => { if (stopPropagation) e.stopPropagation() }

  const onClick = (e: MouseEvent) => {
    stop(e)
    // The click that some browsers still fire after a long-press must not play.
    if (longPressedRef.current) {
      longPressedRef.current = false
      e.preventDefault()
      return
    }
    nav.onClick(e)
  }
  const onTouchStart = (e: TouchEvent) => {
    touchingRef.current = true
    longPressedRef.current = false
    lp.onTouchStart(e)
  }
  const onTouchEnd = () => { touchingRef.current = false; lp.onTouchEnd() }
  // Android fires contextmenu mid-hold: suppress the OS menu only for touch
  // (our sheet replaces it). A mouse right-click keeps the native menu.
  const onContextMenu = (e: MouseEvent) => {
    stop(e)
    if (longPress) longPress.onContextMenu?.(e)
    else if (touchingRef.current) e.preventDefault()
  }

  return (
    <>
      <a
        href={href}
        // Every PlayLink has a long-press (its own chooser or the parent's menu):
        // keep iOS' link-preview callout from popping over it.
        className={className ? `[-webkit-touch-callout:none] ${className}` : '[-webkit-touch-callout:none]'}
        title={title}
        aria-label={aria['aria-label']}
        style={style}
        onClick={onClick}
        onAuxClick={stop}
        onContextMenu={onContextMenu}
        onTouchStart={onTouchStart}
        onTouchMove={lp.onTouchMove}
        onTouchEnd={onTouchEnd}
        onTouchCancel={onTouchEnd}
      >
        {children}
      </a>
      {/* Portal: the link often sits in an <h3> or a transformed card; the sheet
          must not become part of the heading's name or be clipped by it. */}
      {/* React events still bubble through a portal to the link's React
          ancestors (e.g. a card whose own click/Enter plays): stop them here. */}
      {touchChooser && chooserOpen && createPortal(
        <div role="presentation" className="contents" onClick={swallow} onKeyDown={swallow} onAuxClick={swallow}>
          <PlayOpenSheet open onClose={() => setChooserOpen(false)} href={href} onPlay={onPlay} title={chooserTitle} />
        </div>,
        document.body,
      )}
    </>
  )
}
