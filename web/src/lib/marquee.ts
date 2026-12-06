import { useRef, useState, type PointerEvent, type RefObject } from 'react'

export interface Box {
  left: number
  top: number
  width: number
  height: number
}

interface Drag {
  x0: number
  y0: number
  cx: number
  cy: number
  active: boolean
  raf: number
  hits: Set<string>
}

const THRESHOLD = 5 // px before a press becomes a box
const EDGE = 48 // px from the top/bottom where the list scrolls by itself

/**
 * Rubber-band selection inside a scrolling container. Items mark themselves
 * with data-item="<key>". A press on empty space (not on an item or a
 * control) and a drag selects every item the box touches. onStart reports
 * whether a modifier was held (to add to the selection); onSelect gets the
 * keys under the box whenever they change.
 */
export function useMarquee(
  ref: RefObject<HTMLElement | null>,
  opts: { enabled: boolean; onStart: (additive: boolean) => void; onSelect: (keys: Set<string>) => void },
) {
  const [box, setBox] = useState<Box | null>(null)
  const drag = useRef<Drag | null>(null)
  const swallowClick = useRef(false)

  // Container-content coordinates (they move with the scroll).
  const at = (el: HTMLElement, cx: number, cy: number) => {
    const r = el.getBoundingClientRect()
    return { x: cx - r.left + el.scrollLeft, y: cy - r.top + el.scrollTop }
  }

  const update = () => {
    const el = ref.current
    const d = drag.current
    if (!el || !d) return
    const p = at(el, d.cx, d.cy)
    if (!d.active) {
      if (Math.hypot(p.x - d.x0, p.y - d.y0) < THRESHOLD) return
      d.active = true
    }
    const b = { left: Math.min(d.x0, p.x), top: Math.min(d.y0, p.y), width: Math.abs(p.x - d.x0), height: Math.abs(p.y - d.y0) }
    setBox(b)
    const cr = el.getBoundingClientRect()
    const hits = new Set<string>()
    el.querySelectorAll<HTMLElement>('[data-item]').forEach((n) => {
      const r = n.getBoundingClientRect()
      const l = r.left - cr.left + el.scrollLeft
      const t = r.top - cr.top + el.scrollTop
      if (l < b.left + b.width && l + r.width > b.left && t < b.top + b.height && t + r.height > b.top) {
        hits.add(n.dataset.item!)
      }
    })
    if (hits.size !== d.hits.size || [...hits].some((k) => !d.hits.has(k))) {
      d.hits = hits
      opts.onSelect(hits)
    }
  }

  const tick = () => {
    const el = ref.current
    const d = drag.current
    if (!el || !d) return
    if (d.active) {
      const r = el.getBoundingClientRect()
      const dy =
        d.cy < r.top + EDGE ? -Math.ceil((r.top + EDGE - d.cy) / 3) : d.cy > r.bottom - EDGE ? Math.ceil((d.cy - (r.bottom - EDGE)) / 3) : 0
      if (dy) {
        el.scrollTop += dy
        update()
      }
    }
    d.raf = requestAnimationFrame(tick)
  }

  const end = () => {
    const d = drag.current
    if (!d) return
    cancelAnimationFrame(d.raf)
    swallowClick.current = d.active
    drag.current = null
    setBox(null)
  }

  return {
    box,
    /** True (once) if the click that just happened ended a box drag. */
    consumeClick: () => {
      const v = swallowClick.current
      swallowClick.current = false
      return v
    },
    handlers: {
      onPointerDown: (ev: PointerEvent) => {
        const el = ref.current
        if (!opts.enabled || !el || ev.button !== 0 || ev.pointerType === 'touch') return
        if ((ev.target as Element).closest('[data-item], button, a, input, textarea, label, [role="toolbar"], [role="menu"]')) return
        const p = at(el, ev.clientX, ev.clientY)
        // Ignore presses on the scrollbar.
        if (ev.clientX - el.getBoundingClientRect().left >= el.clientWidth) return
        opts.onStart(ev.ctrlKey || ev.metaKey || ev.shiftKey)
        drag.current = { x0: p.x, y0: p.y, cx: ev.clientX, cy: ev.clientY, active: false, raf: requestAnimationFrame(tick), hits: new Set() }
        el.setPointerCapture(ev.pointerId)
      },
      onPointerMove: (ev: PointerEvent) => {
        const d = drag.current
        if (!d) return
        d.cx = ev.clientX
        d.cy = ev.clientY
        update()
      },
      onPointerUp: end,
      onPointerCancel: end,
    },
  }
}
