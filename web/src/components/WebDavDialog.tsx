import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { useState } from 'react'
import { toast } from 'sonner'
import { API_URL, api, errorMessage, unwrap } from '../api/client'
import { formatDate } from '../lib/format'
import { dialogContentCls, dialogOverlayCls } from '../lib/styles'
import { Button, Field, IconButton, Spinner } from '../lib/ui'

const davUrl = `${API_URL}/dav/`

function copy(text: string) {
  void navigator.clipboard?.writeText(text).then(() => toast.success('Copied'))
}

/** WebDAV address plus the app passwords that sign clients in. */
export function WebDavDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const list = useQuery({ queryKey: ['app-passwords'], queryFn: async () => unwrap(await api.GET('/v1/app-passwords')) })
  const [name, setName] = useState('')
  const [created, setCreated] = useState<{ name: string; password: string } | null>(null)
  const create = useMutation({
    mutationFn: async (n: string) => unwrap(await api.POST('/v1/app-passwords', { body: { name: n } })),
    onSuccess: (a) => {
      setCreated({ name: a.name, password: a.password ?? '' })
      setName('')
      void qc.invalidateQueries({ queryKey: ['app-passwords'] })
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
  const revoke = useMutation({
    mutationFn: async (id: string) =>
      unwrap(await api.DELETE('/v1/app-passwords/{id}', { params: { path: { id } } })),
    onSuccess: () => {
      toast.success('Revoked')
      void qc.invalidateQueries({ queryKey: ['app-passwords'] })
    },
    onError: (err) => toast.error(errorMessage(err)),
  })

  return (
    <Dialog.Root open onOpenChange={onClose}>
      <Dialog.Portal>
        <Dialog.Overlay className={dialogOverlayCls} />
        <Dialog.Content className={`${dialogContentCls} max-w-lg`}>
          <div className="mb-4 flex items-start justify-between gap-4">
            <div>
              <Dialog.Title className="text-lg font-semibold tracking-tight">WebDAV access</Dialog.Title>
              <Dialog.Description className="mt-1 text-sm text-muted">
                Use xzdrive from a file manager or phone app. Encrypted files appear decrypted; deletes go to the trash.
              </Dialog.Description>
            </div>
            <Dialog.Close asChild>
              <IconButton label="Close" className="-mt-1 -mr-2">
                <X className="size-5" />
              </IconButton>
            </Dialog.Close>
          </div>

          <div className="space-y-5 text-sm">
            <div>
              <div className="mb-1 font-medium">Address</div>
              <button
                type="button"
                onClick={() => copy(davUrl)}
                className="flex w-full items-center gap-2 rounded-md border border-line px-3 py-2 text-left font-mono text-xs hover:bg-hover"
              >
                <span className="min-w-0 flex-1 truncate">{davUrl}</span>
                <Copy className="size-3.5 shrink-0 text-muted" aria-label="Copy" />
              </button>
              <p className="mt-1 text-xs text-muted">User name: anything. Password: an app password below.</p>
            </div>

            {created && (
              <div className="rounded-md border border-enc/40 bg-enc-soft p-3">
                <div className="mb-1 font-medium">Password for “{created.name}”</div>
                <button
                  type="button"
                  onClick={() => copy(created.password)}
                  className="flex w-full items-center gap-2 rounded-md bg-surface px-3 py-2 text-left font-mono text-sm hover:bg-hover"
                >
                  <span className="min-w-0 flex-1 break-all">{created.password}</span>
                  <Copy className="size-3.5 shrink-0 text-muted" aria-label="Copy" />
                </button>
                <p className="mt-1 text-xs text-muted">Copy it now; it won’t be shown again.</p>
              </div>
            )}

            <form
              className="flex items-end gap-2"
              onSubmit={(e) => {
                e.preventDefault()
                if (name.trim() && !create.isPending) create.mutate(name.trim())
              }}
            >
              <div className="flex-1">
                <Field label="New app password" placeholder="e.g. Phone" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
              <Button type="submit" disabled={!name.trim() || create.isPending}>
                {create.isPending && <Spinner />}
                Create
              </Button>
            </form>

            <div>
              <div className="mb-1 font-medium">App passwords</div>
              {list.isPending ? (
                <Spinner className="size-4 text-muted" />
              ) : list.data?.length ? (
                <ul className="divide-y divide-line rounded-md border border-line">
                  {list.data.map((a) => (
                    <li key={a.id} className="flex items-center gap-3 px-3 py-2">
                      <div className="min-w-0 flex-1">
                        <div className="truncate">{a.name}</div>
                        <div className="text-xs text-muted">
                          Created {formatDate(a.createdAt)} · {a.lastUsedAt ? `last used ${formatDate(a.lastUsedAt)}` : 'never used'}
                        </div>
                      </div>
                      <Button variant="plain" disabled={revoke.isPending} onClick={() => revoke.mutate(a.id)}>
                        Revoke
                      </Button>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-muted">None yet.</p>
              )}
            </div>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
