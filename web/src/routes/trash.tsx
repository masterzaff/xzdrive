import { Link } from '@tanstack/react-router'
import { Lock, RotateCcw, Trash, X } from 'lucide-react'
import { useState } from 'react'
import { errorMessage } from '../api/client'
import { ConfirmDialog } from '../components/overlays'
import { formatDate, formatShortDate, formatSize } from '../lib/format'
import { useEmptyTrash, usePurge, useRestore, useTrashList, type TrashItem } from '../lib/trash'
import { Button, IconButton, Spinner } from '../lib/ui'
import { EntryIcon } from './files'

const parentOf = (p: string) => p.slice(0, p.lastIndexOf('/')) || '/'

export function TrashPage() {
  const list = useTrashList()
  const restore = useRestore()
  const purge = usePurge()
  const empty = useEmptyTrash()
  const [confirm, setConfirm] = useState<TrashItem | 'all' | null>(null)
  const items = list.data ?? []

  return (
    <div className="mx-auto max-w-6xl px-4 pt-6 pb-10 sm:px-6">
      <div className="mt-2 mb-6 flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">Trash</h1>
        <span className="text-sm text-muted">Items are deleted for good after 30 days.</span>
        <div className="flex-1" />
        {items.length > 0 && (
          <Button variant="plain" onClick={() => setConfirm('all')}>
            Empty trash
          </Button>
        )}
      </div>

      {list.isPending && (
        <div className="flex justify-center rounded-lg border border-line p-10 text-muted">
          <Spinner className="size-6" />
        </div>
      )}
      {list.isError && (
        <p className="rounded-lg border border-line p-6 text-sm text-danger">Couldn’t load the trash: {errorMessage(list.error)}</p>
      )}
      {list.data && items.length === 0 && (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed border-line p-16 text-center text-sm text-muted">
          <Trash className="size-8" aria-hidden />
          <p>The trash is empty.</p>
        </div>
      )}
      {items.length > 0 && (
        <div className="overflow-hidden rounded-lg border border-line">
          <table className="w-full table-fixed border-collapse text-left text-sm">
            <thead className="bg-sunken text-xs text-muted">
              <tr>
                <th className="h-9 border-b border-line px-4 font-medium">Name</th>
                <th className="hidden w-56 border-b border-line px-3 font-medium md:table-cell">Was in</th>
                <th className="hidden w-36 border-b border-line px-3 font-medium sm:table-cell">Deleted</th>
                <th className="w-24 border-b border-line px-3 text-right font-medium">Size</th>
                <th className="w-24 border-b border-line" aria-label="Actions" />
              </tr>
            </thead>
            <tbody>
              {items.map((t) => {
                const cell = 'h-11 border-b border-line px-3 group-last:border-b-0'
                const busy = (restore.isPending && restore.variables?.id === t.id) || (purge.isPending && purge.variables?.id === t.id)
                return (
                  <tr key={t.id} className={`group hover:bg-hover ${t.available ? '' : 'opacity-60'}`}>
                    <td className={`${cell} pl-4`}>
                      <span className="flex min-w-0 items-center gap-3">
                        <EntryIcon entry={t} />
                        <span className="truncate">{t.name}</span>
                        {t.encrypted && <Lock className="size-3.5 shrink-0 text-enc" aria-label="Encrypted on the provider" />}
                      </span>
                    </td>
                    <td className={`${cell} hidden truncate text-muted md:table-cell`}>
                      <Link to="/files/$" params={{ _splat: parentOf(t.path).slice(1) }} className="hover:text-fg hover:underline">
                        {parentOf(t.path)}
                      </Link>
                    </td>
                    <td className={`${cell} hidden font-mono text-xs whitespace-nowrap text-muted sm:table-cell`} title={formatDate(t.deletedAt)}>
                      {formatShortDate(t.deletedAt)}
                    </td>
                    <td className={`${cell} text-right font-mono text-xs text-muted`}>{t.isDir ? '—' : formatSize(t.size)}</td>
                    <td className={`${cell} text-right`}>
                      {busy ? (
                        <Spinner className="mr-2 inline size-4 text-muted" />
                      ) : (
                        <span className="inline-flex gap-1 pr-1">
                          <IconButton label={`Restore ${t.name}`} disabled={!t.available} onClick={() => restore.mutate(t)}>
                            <RotateCcw className="size-4" />
                          </IconButton>
                          <IconButton label={`Delete ${t.name} for good`} disabled={!t.available} onClick={() => setConfirm(t)}>
                            <X className="size-4" />
                          </IconButton>
                        </span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {confirm && (
        <ConfirmDialog
          open
          onOpenChange={() => setConfirm(null)}
          title={confirm === 'all' ? 'Empty the trash?' : `Delete “${confirm.name}” for good?`}
          description={
            confirm === 'all'
              ? `All ${items.length} ${items.length === 1 ? 'item' : 'items'} are deleted from their providers. This can’t be undone in xzdrive.`
              : 'It’s deleted from the provider. This can’t be undone in xzdrive.'
          }
          confirmLabel={confirm === 'all' ? 'Empty trash' : 'Delete for good'}
          busy={empty.isPending || purge.isPending}
          onConfirm={() =>
            confirm === 'all'
              ? empty.mutate(undefined, { onSuccess: () => setConfirm(null) })
              : purge.mutate(confirm, { onSuccess: () => setConfirm(null) })
          }
        />
      )}
    </div>
  )
}
