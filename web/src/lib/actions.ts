import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type components } from '../api/client'
import { queryClient } from './queryClient'

type CreateMount = components['schemas']['CreateMount']

/** Refetch everything that shows files, folders or mounts. */
function useRefresh() {
  const qc = useQueryClient()
  return () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ['list'] }),
      qc.invalidateQueries({ queryKey: ['policy'] }),
      qc.invalidateQueries({ queryKey: ['mounts'] }),
      qc.invalidateQueries({ queryKey: ['favorites'] }),
      qc.invalidateQueries({ queryKey: ['recent'] }),
    ])
}

/** A mutation that refreshes listings and reports the outcome as a toast. */
function useAction<V>(fn: (v: V) => Promise<unknown>, done: (v: V) => string) {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: fn,
    onSuccess: async (_, v) => {
      await refresh()
      toast.success(done(v))
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}

export const baseName = (p: string) => p.slice(p.lastIndexOf('/') + 1)
export const parentOf = (p: string) => p.slice(0, p.lastIndexOf('/')) || '/'

export function useMkdir() {
  return useAction(
    async (path: string) => unwrap(await api.POST('/v1/fs/mkdir', { body: { path } })),
    (path) => `Created “${baseName(path)}”`,
  )
}

export function useMove() {
  return useAction(
    async (v: { from: string; to: string }) => unwrap(await api.POST('/v1/fs/move', { body: v })),
    (v) => `Renamed to “${baseName(v.to)}”`,
  )
}

export function useSetPolicy() {
  return useAction(
    async (v: { path: string; encrypt: boolean | null }) => unwrap(await api.PUT('/v1/fs/policy', { body: v })),
    (v) =>
      v.encrypt == null
        ? `“${baseName(v.path)}” now inherits its encryption setting`
        : `New uploads in “${baseName(v.path)}” will ${v.encrypt ? '' : 'not '}be encrypted`,
  )
}

export function useCreateMount() {
  return useAction(
    async (body: CreateMount) => unwrap(await api.POST('/v1/mounts', { body })),
    (b) => `Added drive “${b.name}”`,
  )
}

export function useDeleteMount() {
  return useAction(
    async (name: string) => unwrap(await api.DELETE('/v1/mounts/{name}', { params: { path: { name } } })),
    (name) => `Detached “${name}”`,
  )
}

export function useRenameMount() {
  return useAction(
    async (v: { name: string; to: string }) =>
      unwrap(await api.PATCH('/v1/mounts/{name}', { params: { path: { name: v.name } }, body: { name: v.to } })),
    (v) => `Renamed “${v.name}” to “${v.to}”`,
  )
}

export function useMountEncryptDefault() {
  return useAction(
    async (v: { name: string; encryptDefault: boolean }) =>
      unwrap(
        await api.PATCH('/v1/mounts/{name}', {
          params: { path: { name: v.name } },
          body: { encryptDefault: v.encryptDefault },
        }),
      ),
    (v) => `New uploads in “${v.name}” will ${v.encryptDefault ? '' : 'not '}be encrypted by default`,
  )
}

/**
 * Opens a file through a signed link. The tab is opened before the request so
 * popup blockers treat it as a direct result of the click.
 */
export async function openFile(path: string, download: boolean) {
  const tab = download ? null : window.open('about:blank', '_blank')
  try {
    const { url } = unwrap(await api.POST('/v1/fs/link', { body: { path, download } }))
    void queryClient.invalidateQueries({ queryKey: ['recent'] })
    if (tab) {
      tab.opener = null
      tab.location.href = url
    } else {
      window.location.href = url
    }
  } catch (err) {
    tab?.close()
    toast.error(errorMessage(err))
  }
}
