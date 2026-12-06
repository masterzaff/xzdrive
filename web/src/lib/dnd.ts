import { useRef, useState, type DragEvent } from 'react'

// Items dragged inside the app carry their paths under this type; files
// dragged in from the desktop carry "Files" instead.
const MIME = 'application/x-xzdrive-paths'

export function setDragPaths(ev: DragEvent, paths: string[]) {
  ev.dataTransfer.setData(MIME, JSON.stringify(paths))
  ev.dataTransfer.setData('text/plain', paths.join('\n'))
  ev.dataTransfer.effectAllowed = 'copyMove'
}

export const isAppDrag = (ev: DragEvent) => ev.dataTransfer.types.includes(MIME)
export const isFileDrag = (ev: DragEvent) => ev.dataTransfer.types.includes('Files')

/** Holding Ctrl (Alt/Option on a Mac) while dropping copies instead of moving. */
export const isCopy = (ev: DragEvent) => ev.ctrlKey || ev.altKey

export function getDragPaths(ev: DragEvent): string[] {
  try {
    const v = JSON.parse(ev.dataTransfer.getData(MIME)) as unknown
    return Array.isArray(v) ? v.filter((p): p is string => typeof p === 'string') : []
  } catch {
    return []
  }
}

/**
 * Makes an element a drop target for app items (and, with onFiles, desktop
 * files). `over` is true while something droppable hovers it; onHover fires
 * after a pause (to spring folders open).
 */
export function useDropTarget(opts: {
  /** copy: Ctrl (or Alt/Option) was held on drop. */
  onPaths: (paths: string[], copy: boolean) => void
  onFiles?: (ev: DragEvent) => void
  onHover?: () => void
  disabled?: boolean
}) {
  const [over, setOver] = useState(false)
  const depth = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const accepts = (ev: DragEvent) => !opts.disabled && (isAppDrag(ev) || (!!opts.onFiles && isFileDrag(ev)))
  const leave = () => {
    depth.current = 0
    setOver(false)
    clearTimeout(timer.current)
  }
  return {
    over,
    props: {
      onDragEnter: (ev: DragEvent) => {
        if (!accepts(ev)) return
        ev.preventDefault()
        ev.stopPropagation()
        if (depth.current++ === 0) {
          setOver(true)
          if (opts.onHover) timer.current = setTimeout(opts.onHover, 700)
        }
      },
      onDragOver: (ev: DragEvent) => {
        if (!accepts(ev)) return
        ev.preventDefault()
        ev.stopPropagation()
        ev.dataTransfer.dropEffect = isAppDrag(ev) && isCopy(ev) ? 'copy' : 'move'
      },
      onDragLeave: (ev: DragEvent) => {
        if (!accepts(ev)) return
        ev.stopPropagation()
        if (--depth.current <= 0) leave()
      },
      onDrop: (ev: DragEvent) => {
        if (!accepts(ev)) return
        ev.preventDefault()
        ev.stopPropagation()
        leave()
        if (isAppDrag(ev)) opts.onPaths(getDragPaths(ev), isCopy(ev))
        else opts.onFiles?.(ev)
      },
    },
  }
}
