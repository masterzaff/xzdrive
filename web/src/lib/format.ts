const UNITS = ['B', 'KB', 'MB', 'GB', 'TB']

export function formatSize(bytes: number): string {
  if (bytes < 0) return '—'
  let n = bytes
  let i = 0
  while (n >= 1024 && i < UNITS.length - 1) {
    n /= 1024
    i++
  }
  return `${i === 0 ? n : n.toFixed(1)} ${UNITS[i]}`
}

export function formatDate(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1971) return '—'
  return d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}

/** Compact date for lists: the time today, "Sep 26" this year, else "May 25, 2021". */
export function formatShortDate(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1971) return '—'
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString(undefined, { timeStyle: 'short' })
  if (d.getFullYear() === now.getFullYear()) return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
  return d.toLocaleDateString(undefined, { dateStyle: 'medium' })
}

/** "/a/b/c" → [{name:"a", path:"/a"}, {name:"b", path:"/a/b"}, ...] */
export function crumbs(path: string): { name: string; path: string }[] {
  const parts = path.split('/').filter(Boolean)
  return parts.map((name, i) => ({ name, path: '/' + parts.slice(0, i + 1).join('/') }))
}

/** Router pathname "/files/a%20b/c" → virtual path "/a b/c". */
export function currentDir(pathname: string): string {
  if (!/^\/files(\/|$)/.test(pathname)) return '/' // e.g. /trash: not inside a drive
  const rest = pathname.replace(/^\/files\/?/, '')
  return '/' + rest.split('/').filter(Boolean).map(decodeURIComponent).join('/')
}

export type DriveUsage = { total?: number; used?: number; free?: number }

/** "12.3 GB free of 15 GB", "12.3 GB free", "3 GB used", or null when unknown. */
export function usageText(u?: DriveUsage): string | null {
  if (!u) return null
  if (u.free != null && u.total != null) return `${formatSize(u.free)} free of ${formatSize(u.total)}`
  if (u.free != null) return `${formatSize(u.free)} free`
  if (u.used != null) return `${formatSize(u.used)} used`
  return null
}

/** How full a drive is, 0–1, when its total is known. */
export function usageFraction(u?: DriveUsage): number | null {
  if (!u?.total || u.free == null) return null
  return Math.min(1, Math.max(0, (u.total - u.free) / u.total))
}
