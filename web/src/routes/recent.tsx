import { Link } from '@tanstack/react-router'
import { Clock } from 'lucide-react'
import { errorMessage } from '../api/client'
import { parentOf } from '../lib/actions'
import { useOpenDialog } from '../lib/dialogs'
import { formatDate, formatShortDate } from '../lib/format'
import { useClearRecent, useRecent } from '../lib/shortcuts'
import { Button, Spinner } from '../lib/ui'
import { EntryIcon } from './files'

export function RecentPage() {
  const list = useRecent()
  const clear = useClearRecent()
  const openDialog = useOpenDialog()
  const items = list.data ?? []

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto max-w-6xl px-4 pt-6 pb-10 sm:px-6">
        <div className="mt-2 mb-6 flex flex-wrap items-center gap-3">
          <h1 className="text-2xl font-semibold tracking-tight">Recent</h1>
          <span className="text-sm text-muted">Files you opened or uploaded in xzdrive.</span>
          <div className="flex-1" />
          {items.length > 0 && (
            <Button variant="plain" disabled={clear.isPending} onClick={() => clear.mutate()}>
              Clear
            </Button>
          )}
        </div>

        {list.isPending && (
          <div className="flex justify-center rounded-lg border border-line p-10 text-muted">
            <Spinner className="size-6" />
          </div>
        )}
        {list.isError && (
          <p className="rounded-lg border border-line p-6 text-sm text-danger">
            Couldn’t load recent files: {errorMessage(list.error)}
          </p>
        )}
        {list.data && items.length === 0 && (
          <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed border-line p-16 text-center text-sm text-muted">
            <Clock className="size-8" aria-hidden />
            <p>Nothing yet. Files you open or upload show up here.</p>
          </div>
        )}
        {items.length > 0 && (
          <div className="overflow-hidden rounded-lg border border-line">
            <table className="w-full table-fixed border-collapse text-left text-sm">
              <thead className="bg-sunken text-xs text-muted">
                <tr>
                  <th className="h-9 border-b border-line px-4 font-medium">Name</th>
                  <th className="hidden w-64 border-b border-line px-3 font-medium md:table-cell">Location</th>
                  <th className="w-56 border-b border-line px-3 font-medium">When</th>
                </tr>
              </thead>
              <tbody>
                {items.map((r) => {
                  const cell = 'h-11 border-b border-line px-3 group-last:border-b-0'
                  return (
                    <tr key={r.path} className="group hover:bg-hover">
                      <td className={`${cell} pl-4`}>
                        <button
                          type="button"
                          onClick={() => openDialog({ kind: 'preview', items: [{ path: r.path, name: r.name }], index: 0 })}
                          className="flex w-full min-w-0 items-center gap-3 text-left hover:underline"
                          title={`Open ${r.name}`}
                        >
                          <EntryIcon entry={{ name: r.name, isDir: false }} />
                          <span className="truncate">{r.name}</span>
                        </button>
                      </td>
                      <td className={`${cell} hidden truncate text-muted md:table-cell`}>
                        <Link
                          to="/files/$"
                          params={{ _splat: parentOf(r.path).slice(1) }}
                          className="hover:text-fg hover:underline"
                        >
                          {parentOf(r.path)}
                        </Link>
                      </td>
                      <td className={`${cell} text-xs text-muted`}>
                        <span className="capitalize">{r.action}</span>{' '}
                        <span className="font-mono whitespace-nowrap" title={formatDate(r.at)}>
                          {formatShortDate(r.at)}
                        </span>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
