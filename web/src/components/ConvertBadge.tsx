import { Lock, LockOpen } from 'lucide-react'
import type { ConvertState } from '../lib/jobs'

/** A pill on a file or folder while it's being encrypted or decrypted. */
export function ConvertBadge({ s, compact }: { s: ConvertState; compact?: boolean }) {
  const verb = s.encrypt ? 'Encrypting' : 'Decrypting'
  const Icon = s.encrypt ? Lock : LockOpen
  const working = s.phase === 'working'
  const label = working ? (s.pct != null ? `${verb} ${s.pct}%` : `${verb}…`) : 'Queued'
  return (
    <span
      role="status"
      title={working ? label : `Waiting to ${s.encrypt ? 'encrypt' : 'decrypt'}`}
      className={`relative inline-flex shrink-0 items-center gap-1 overflow-hidden rounded-full px-2 text-xs leading-5 ${
        working ? 'bg-enc-soft text-enc' : 'border border-line text-muted'
      }`}
    >
      {working && (
        <span
          aria-hidden
          className={`absolute inset-y-0 left-0 bg-enc/15 transition-[width] duration-700 ${s.pct == null ? 'w-full animate-pulse' : ''}`}
          style={s.pct != null ? { width: `${s.pct}%` } : undefined}
        />
      )}
      <Icon className={`relative size-3 ${working ? 'animate-pulse' : ''}`} aria-hidden />
      {!compact && <span className="relative font-mono tabular-nums">{label}</span>}
      {compact && <span className="sr-only">{label}</span>}
    </span>
  )
}
