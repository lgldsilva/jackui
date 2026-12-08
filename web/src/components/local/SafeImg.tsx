import { useEffect, useRef } from 'react'

type Props = {
  readonly src: string
  readonly alt: string
  readonly className?: string
  readonly loading?: 'lazy' | 'eager'
  readonly onError: () => void
}

// SafeImg attaches the native 'error' listener via ref so thumbnail fallbacks
// work without triggering jsx-a11y/no-noninteractive-element-interactions.
export function SafeImg({ src, alt, className, loading, onError }: Props) {
  const ref = useRef<HTMLImageElement>(null)
  const cbRef = useRef(onError)
  cbRef.current = onError

  useEffect(() => {
    const el = ref.current
    if (!el) return
    const handle = () => cbRef.current()
    el.addEventListener('error', handle)
    return () => el.removeEventListener('error', handle)
  }, [src])

  return <img ref={ref} src={src} alt={alt} loading={loading} className={className} />
}
