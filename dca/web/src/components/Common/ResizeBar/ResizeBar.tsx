import { MouseEvent, useEffect, useRef } from 'react'

export default function ResizeBar({ oriWidth, setWidth, className, maxWidth = 500, minWidth = 150, label = 'Resize sidebar' }: {
  oriWidth: number, setWidth: (width: number) => void, className?: string, maxWidth?: number, minWidth?: number, label?: string,
}) {
  const stop = useRef<() => void>(() => {})
  const clamp = (width: number) => Math.max(minWidth, Math.min(maxWidth, width))
  useEffect(() => () => stop.current(), [])
  const resize = (event: MouseEvent<HTMLDivElement>) => {
    event.preventDefault()
    stop.current()
    const start = event.clientX
    const move = (next: globalThis.MouseEvent) => setWidth(clamp(oriWidth + next.clientX - start))
    const finish = () => {
      document.removeEventListener('mousemove', move)
      document.removeEventListener('mouseup', finish)
    }
    stop.current = finish
    document.addEventListener('mousemove', move)
    document.addEventListener('mouseup', finish)
  }
  return <div className={className} role="separator" tabIndex={0} aria-label={label} aria-orientation="vertical"
    aria-valuemin={minWidth} aria-valuemax={maxWidth} aria-valuenow={oriWidth} onMouseDown={resize}
    onKeyDown={event => {
      if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
        event.preventDefault()
        setWidth(clamp(oriWidth + (event.key === 'ArrowLeft' ? -16 : 16)))
      }
    }} />
}
