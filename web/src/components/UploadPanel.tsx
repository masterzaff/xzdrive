import { Check, ChevronDown, ChevronUp, Lock, RotateCw, X } from 'lucide-react'
import { useState } from 'react'
import { formatSize } from '../lib/format'
import { IconButton, Spinner } from '../lib/ui'
import { cancel, clearFinished, retry, useUploads, type Upload } from '../lib/uploads'

/** Floating progress card, bottom-right, shown while there are uploads. */
export function UploadPanel() {
  const uploads = useUploads()
  const [open, setOpen] = useState(true)
  if (!uploads.length) return null

  const active = uploads.filter((u) => u.state === 'queued' || u.state === 'uploading' || u.state === 'finalizing')
  const failed = uploads.filter((u) => u.state === 'error').length
  const total = uploads.reduce((n, u) => n + (u.state === 'cancelled' ? 0 : u.size), 0)
  const sent = uploads.reduce((n, u) => n + (u.state === 'cancelled' ? 0 : u.sent), 0)
  const title = active.length
    ? `Uploading ${active.length} ${active.length === 1 ? 'file' : 'files'}`
    : failed
      ? `${failed} ${failed === 1 ? 'upload' : 'uploads'} failed`
      : `${uploads.filter((u) => u.state === 'done').length} uploaded`

  return (
    <section
      aria-label="Uploads"
      className="fixed right-4 bottom-4 z-30 w-[min(24rem,calc(100vw-2rem))] overflow-hidden rounded-lg bg-surface shadow-pop"
    >
      <header className="flex items-center gap-2 border-b border-line py-2 pr-2 pl-4">
        {active.length > 0 && <Spinner className="size-4 text-muted" />}
        <h2 className="flex-1 text-sm font-medium">{title}</h2>
        {active.length > 0 && (
          <span className="font-mono text-xs text-muted">{total ? Math.floor((sent / total) * 100) : 0}%</span>
        )}
        <IconButton label={open ? 'Collapse' : 'Expand'} onClick={() => setOpen(!open)}>
          {open ? <ChevronDown className="size-4" /> : <ChevronUp className="size-4" />}
        </IconButton>
        {!active.length && (
          <IconButton label="Close" onClick={clearFinished}>
            <X className="size-4" />
          </IconButton>
        )}
      </header>
      {active.length > 0 && (
        <div className="h-0.5 bg-line">
          <div className="h-full bg-fg transition-[width]" style={{ width: `${total ? (sent / total) * 100 : 0}%` }} />
        </div>
      )}
      {open && (
        <ul className="max-h-72 overflow-y-auto py-1">
          {uploads.map((u) => (
            <Row key={u.key} u={u} />
          ))}
        </ul>
      )}
    </section>
  )
}

function Row({ u }: { u: Upload }) {
  const pct = u.size ? Math.floor((u.sent / u.size) * 100) : 100
  const status =
    u.state === 'queued'
      ? 'Waiting'
      : u.state === 'uploading'
        ? `${formatSize(u.sent)} of ${formatSize(u.size)}`
        : u.state === 'finalizing'
          ? u.encrypt
            ? 'Encrypting and saving…'
            : 'Saving to the drive…'
          : u.state === 'done'
            ? `${formatSize(u.size)} · ${u.dir}`
            : u.state === 'cancelled'
              ? 'Cancelled'
              : (u.error ?? 'Failed')
  return (
    <li className="group flex items-center gap-3 px-4 py-2">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 text-sm">
          <span className="truncate">{u.name}</span>
          {u.encrypt && <Lock className="size-3 shrink-0 text-enc" aria-label="Encrypted" />}
        </div>
        <div className={`truncate text-xs ${u.state === 'error' ? 'text-danger' : 'text-muted'}`} title={status}>
          {status}
        </div>
        {u.state === 'uploading' && (
          <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-line">
            <div className="h-full rounded-full bg-fg transition-[width]" style={{ width: `${pct}%` }} />
          </div>
        )}
      </div>
      {u.state === 'done' && <Check className="size-4 shrink-0 text-enc" aria-label="Done" />}
      {u.state === 'finalizing' && <Spinner className="size-4 shrink-0 text-muted" />}
      {(u.state === 'error' || u.state === 'cancelled') && (
        <IconButton label="Retry" onClick={() => retry(u.key)}>
          <RotateCw className="size-4" />
        </IconButton>
      )}
      {(u.state === 'queued' || u.state === 'uploading') && (
        <IconButton label="Cancel" className="opacity-0 group-hover:opacity-100 focus:opacity-100" onClick={() => cancel(u.key)}>
          <X className="size-4" />
        </IconButton>
      )}
    </li>
  )
}
