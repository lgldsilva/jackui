import { Link } from 'react-router-dom'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronLeft, ChevronRight } from 'lucide-react'

type HomeRailProps = {
  readonly title: string
  readonly href?: string
  readonly seeAllLabel?: string
  readonly children: React.ReactNode
  readonly empty?: boolean
}

export function HomeRail({ title, href, seeAllLabel, children, empty }: HomeRailProps) {
  const { t } = useTranslation()
  const track = useRef<HTMLDivElement>(null)
  const [edges, setEdges] = useState({ prev: false, next: false })
  useEffect(() => {
    const el = track.current
    if (!el) return
    function update() {
      if (!el) return
      const prev = el.scrollLeft > 1
      const next = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
      setEdges(old => old.prev === prev && old.next === next ? old : { prev, next })
    }
    const observer = typeof ResizeObserver === 'function' ? new ResizeObserver(update) : null
    observer?.observe(el)
    if (el.firstElementChild) observer?.observe(el.firstElementChild)
    el.addEventListener('scroll', update)
    update()
    return () => {
      observer?.disconnect()
      el.removeEventListener('scroll', update)
    }
  }, [children, empty])
  function move(direction: number) {
    const el = track.current
    if (el) el.scrollBy({ left: direction * el.clientWidth, behavior: 'auto' })
  }
  if (empty) return null
  return (
    <section className="flex flex-col gap-3">
      <div className="flex items-center justify-between gap-3 px-1">
        <h2 className="mr-auto text-lg font-semibold text-text-primary tracking-tight">{title}</h2>
        {href && (
          <Link
            to={href}
            className="text-sm min-h-11 text-text-secondary hover:text-[var(--accent)] flex items-center gap-0.5"
          >
            {seeAllLabel} <ChevronRight className="w-3.5 h-3.5" />
          </Link>
        )}
        {(edges.prev || edges.next) && <div className="rail-controls hidden gap-2">
          <button type="button" aria-label={t('desktop.prev', { title })} disabled={!edges.prev} onClick={() => move(-1)}>
            <ChevronLeft size={18} aria-hidden />
          </button>
          <button type="button" aria-label={t('desktop.next', { title })} disabled={!edges.next} onClick={() => move(1)}>
            <ChevronRight size={18} aria-hidden />
          </button>
        </div>}
      </div>
      <div ref={track} className="home-track flex gap-3 overflow-x-auto pb-2 snap-x snap-mandatory [scrollbar-width:thin]">
        {children}
      </div>
    </section>
  )
}

export function homeCardClass(): string {
  return 'snap-start shrink-0 home-tile'
}
