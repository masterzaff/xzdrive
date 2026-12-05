import { useLocation, useNavigate, useSearch } from '@tanstack/react-router'
import { Search } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

/** Name search; typing updates /search?q= (debounced). "/" focuses it. */
export function SearchBox({ autoFocus }: { autoFocus?: boolean }) {
  const navigate = useNavigate()
  const onSearch = useLocation().pathname === '/search'
  const urlQ = useSearch({ strict: false }) as { q?: string }
  const [value, setValue] = useState(onSearch ? (urlQ.q ?? '') : '')
  const input = useRef<HTMLInputElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)

  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      const t = ev.target as HTMLElement
      if (ev.key === '/' && !t.closest('input, textarea, [contenteditable="true"]')) {
        ev.preventDefault()
        input.current?.focus()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const go = (q: string, replace: boolean) => navigate({ to: '/search', search: { q }, replace })

  return (
    <label className="relative block w-full">
      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted" aria-hidden />
      <input
        ref={input}
        type="search"
        aria-label="Search all drives"
        placeholder="Search all drives…"
        autoFocus={autoFocus}
        value={onSearch ? value : ''}
        onFocus={() => !onSearch && setValue('')}
        onChange={(e) => {
          const q = e.target.value
          setValue(q)
          clearTimeout(timer.current)
          timer.current = setTimeout(() => go(q, onSearch), 200)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            clearTimeout(timer.current)
            go(value, onSearch)
          }
          if (e.key === 'Escape') input.current?.blur()
        }}
        className="h-8 w-full rounded-md border border-line bg-surface pr-8 pl-8 text-sm outline-none transition placeholder:text-muted focus:border-muted focus:ring-2 focus:ring-line"
      />
      <kbd className="pointer-events-none absolute top-1/2 right-2 -translate-y-1/2 rounded border border-line px-1 font-mono text-[10px] text-muted">
        /
      </kbd>
    </label>
  )
}
