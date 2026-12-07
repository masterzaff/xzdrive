import { ArchiveRestore, Check, ChevronDown, ChevronUp, Copy, FolderInput, Lock, LockOpen, RotateCw, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { baseName } from '../lib/actions'
import { formatSize } from '../lib/format'
import { convertOf, describeJob, isActive, isWatched, onJobStarted, skippedList, skippedSummary, transferOf, useJobActions, useJobs, type Job } from '../lib/jobs'
import { IconButton, Spinner } from '../lib/ui'
import { cancel, clearFinished, retry, useUploads, type Upload } from '../lib/uploads'

const plural = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

/**
 * Floating card, bottom-right: uploads from this tab and background jobs
 * (copies, moves between drives). Failed jobs from earlier stay until
 * retried or dismissed.
 */
export function ActivityPanel() {
  const uploads = useUploads()
  const jobsQ = useJobs()
  const actions = useJobActions()
  const [open, setOpen] = useState(true)
  const [hidden, setHidden] = useState<ReadonlySet<string>>(() => new Set())
  useEffect(() => {
    onJobStarted(() => setOpen(true))
    return () => onJobStarted(() => {})
  }, [])

  const jobs = (jobsQ.data ?? []).filter(
    (j) => !hidden.has(j.id) && (isActive(j) || j.state === 'failed' || isWatched(j.id)),
  )
  if (!uploads.length && !jobs.length) return null

  const activeUploads = uploads.filter((u) => u.state === 'queued' || u.state === 'uploading' || u.state === 'finalizing')
  const activeJobs = jobs.filter(isActive)
  const active = activeUploads.length + activeJobs.length
  const failed = uploads.filter((u) => u.state === 'error').length + jobs.filter((j) => j.state === 'failed').length

  // Overall bytes across what's in progress.
  const total =
    activeUploads.reduce((n, u) => n + u.size, 0) + activeJobs.reduce((n, j) => n + j.progress.bytes, 0)
  const sent =
    activeUploads.reduce((n, u) => n + u.sent, 0) + activeJobs.reduce((n, j) => n + j.progress.bytesDone, 0)
  const pct = total ? Math.min(100, Math.floor((sent / total) * 100)) : 0

  const title = active
    ? activeJobs.length === 0
      ? `Uploading ${plural(activeUploads.length, 'file')}`
      : activeUploads.length === 0 && activeJobs.length === 1
        ? describeJob(activeJobs[0]).title
        : `${plural(active, 'task')} in progress`
    : failed
      ? `${failed} failed`
      : 'All done'

  const close = () => {
    clearFinished()
    setHidden(new Set([...hidden, ...jobs.filter((j) => !isActive(j)).map((j) => j.id)]))
    if (jobs.some((j) => j.state === 'done' || j.state === 'canceled')) void actions.clear()
  }

  return (
    <section
      aria-label="Activity"
      className="fixed right-4 bottom-4 z-30 w-[min(24rem,calc(100vw-2rem))] overflow-hidden rounded-lg bg-surface shadow-pop"
    >
      <header className="flex items-center gap-2 border-b border-line py-2 pr-2 pl-4">
        {active > 0 && <Spinner className="size-4 text-muted" />}
        <h2 className="min-w-0 flex-1 truncate text-sm font-medium">{title}</h2>
        {active > 0 && total > 0 && <span className="font-mono text-xs text-muted">{pct}%</span>}
        <IconButton label={open ? 'Collapse' : 'Expand'} onClick={() => setOpen(!open)}>
          {open ? <ChevronDown className="size-4" /> : <ChevronUp className="size-4" />}
        </IconButton>
        {!active && (
          <IconButton label="Close" onClick={close}>
            <X className="size-4" />
          </IconButton>
        )}
      </header>
      {active > 0 && (
        <div className="h-0.5 bg-line">
          <div className="h-full bg-fg transition-[width]" style={{ width: `${pct}%` }} />
        </div>
      )}
      {open && (
        <ul className="max-h-72 overflow-y-auto py-1">
          {jobs.map((j) => (
            <JobRow key={j.id} j={j} actions={actions} onDismiss={() => setHidden(new Set([...hidden, j.id]))} />
          ))}
          {uploads.map((u) => (
            <UploadRow key={u.key} u={u} />
          ))}
        </ul>
      )}
    </section>
  )
}

function Bar({ value, max }: { value: number; max: number }) {
  return (
    <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-line">
      <div className="h-full rounded-full bg-fg transition-[width]" style={{ width: `${max ? Math.min(100, (value / max) * 100) : 0}%` }} />
    </div>
  )
}

function minutesUntil(iso: string) {
  const m = Math.ceil((Date.parse(iso) - Date.now()) / 60_000)
  return m <= 1 ? 'a minute' : `${m} minutes`
}

function JobRow({ j, actions, onDismiss }: { j: Job; actions: ReturnType<typeof useJobActions>; onDismiss: () => void }) {
  const { title, dest } = describeJob(j)
  const p = j.progress
  const icon =
    j.kind === 'backup' ? <ArchiveRestore /> : j.kind === 'convert' ? convertOf(j).encrypt ? <Lock /> : <LockOpen /> : transferOf(j).move ? <FolderInput /> : <Copy />
  // Backups count places written to, not files.
  const unit = j.kind === 'backup' ? 'place' : 'file'
  const where = dest ? ` · ${dest}` : ''
  let status: string
  switch (j.state) {
    case 'running':
      status = p.items
        ? `${p.itemsDone} of ${plural(p.items, unit)} · ${formatSize(p.bytesDone)} of ${formatSize(p.bytes)}`
        : 'Starting…'
      break
    case 'queued':
      status = j.nextRunAt
        ? `Trying again in ${minutesUntil(j.nextRunAt)}${j.reason ? ` · ${j.reason}` : ''}`
        : 'Waiting'
      break
    case 'done':
      status = `${p.items ? `${plural(p.items, unit)} · ${formatSize(p.bytes)}` : 'Done'}${where}`
      break
    case 'canceled':
      status = p.itemsDone ? `Canceled after ${plural(p.itemsDone, unit)}` : 'Canceled'
      break
    default:
      status = j.reason || 'Failed'
  }
  const skipped = skippedSummary(j)
  const detail = j.state === 'running' && p.current ? `Now: ${p.current}` : j.error ? `${status}\n\n${j.error}` : status
  return (
    <li className="group flex items-center gap-3 px-4 py-2">
      <span className="shrink-0 text-muted [&>svg]:size-4" aria-hidden>
        {icon}
      </span>
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm" title={title}>
          {title}
        </div>
        <div className={`truncate text-xs ${j.state === 'failed' ? 'text-danger' : 'text-muted'}`} title={detail}>
          {status}
        </div>
        {skipped && (
          <div className="truncate text-xs text-muted" title={skippedList(j)}>
            {skipped}
          </div>
        )}
        {j.state === 'running' && p.bytes > 0 && <Bar value={p.bytesDone} max={p.bytes} />}
        {j.state === 'running' && p.current && (
          <div className="mt-1 truncate text-xs text-muted" title={p.current}>
            {baseName(p.current)}
          </div>
        )}
      </div>
      {j.state === 'done' && <Check className="size-4 shrink-0 text-enc" aria-label="Done" />}
      {(j.state === 'failed' || j.state === 'canceled' || (j.state === 'queued' && j.nextRunAt)) && (
        <IconButton label={j.state === 'queued' ? 'Try now' : 'Retry'} onClick={() => void actions.retry(j.id)}>
          <RotateCw className="size-4" />
        </IconButton>
      )}
      {isActive(j) && (
        <IconButton label="Cancel" className="opacity-0 group-hover:opacity-100 focus:opacity-100" onClick={() => void actions.cancel(j.id)}>
          <X className="size-4" />
        </IconButton>
      )}
      {j.state === 'failed' && (
        <IconButton
          label="Dismiss"
          onClick={() => {
            onDismiss()
            void actions.remove(j.id)
          }}
        >
          <X className="size-4" />
        </IconButton>
      )}
    </li>
  )
}

function UploadRow({ u }: { u: Upload }) {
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
        {u.state === 'uploading' && <Bar value={u.sent} max={u.size} />}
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
