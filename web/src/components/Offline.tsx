import { CloudOff, RotateCw } from 'lucide-react'
import { API_URL } from '../api/client'
import { Button, Spinner } from '../lib/ui'

const host = (() => {
  try {
    return new URL(API_URL).host
  } catch {
    return API_URL
  }
})()

/** Full screen, when the server can't be reached on first load. */
export function OfflinePage({ checking, onRetry }: { checking: boolean; onRetry: () => void }) {
  return (
    <div className="flex min-h-dvh items-center justify-center p-4">
      <div className="flex w-full max-w-sm flex-col items-center text-center">
        <div className="mb-8 flex items-center gap-2 font-semibold tracking-tight">
          <span className="flex size-6 items-center justify-center rounded-md bg-accent font-mono text-[11px] font-bold text-accent-fg">
            xz
          </span>
          <span>drive</span>
        </div>
        <div className="relative mb-6 flex size-20 items-center justify-center rounded-full bg-sunken">
          <span className="absolute inset-0 animate-ping rounded-full bg-sunken opacity-60 [animation-duration:2.5s]" aria-hidden />
          <CloudOff className="relative size-8 text-muted" aria-hidden />
        </div>
        <h1 className="text-xl font-semibold tracking-tight">Can’t reach the server</h1>
        <p className="mt-2 text-sm leading-6 text-muted">
          xzdrive at <span className="font-mono text-fg">{host}</span> isn’t answering. It may be restarting, or this
          device is offline. The page reconnects by itself.
        </p>
        <div className="mt-6 flex h-9 items-center gap-3">
          <Button variant="plain" disabled={checking} onClick={onRetry}>
            {checking ? <Spinner /> : <RotateCw className="size-4" />}
            {checking ? 'Checking…' : 'Try now'}
          </Button>
        </div>
      </div>
    </div>
  )
}

/** A strip above the app when the server drops out after it loaded. */
export function OfflineBanner({ checking, onRetry }: { checking: boolean; onRetry: () => void }) {
  return (
    <div role="status" className="border-b border-warn-line bg-warn-soft px-4 py-2 text-sm">
      <div className="mx-auto flex max-w-6xl items-center gap-2">
        <CloudOff className="size-4 shrink-0" aria-hidden />
        <span className="mr-auto">Lost connection to the server. Reconnecting…</span>
        <button
          type="button"
          onClick={onRetry}
          disabled={checking}
          className="inline-flex items-center gap-1.5 rounded px-2 py-0.5 font-medium hover:bg-hover disabled:opacity-60"
        >
          {checking ? <Spinner className="size-3.5" /> : <RotateCw className="size-3.5" />}
          {checking ? 'Checking' : 'Retry'}
        </button>
      </div>
    </div>
  )
}
