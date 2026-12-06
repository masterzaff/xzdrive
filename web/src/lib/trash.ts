import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type components } from '../api/client'

export type TrashItem = components['schemas']['TrashItem']

const baseName = (p: string) => p.slice(p.lastIndexOf('/') + 1)

export function useTrashList() {
  return useQuery({ queryKey: ['trash'], queryFn: async () => unwrap(await api.GET('/v1/trash')) })
}

function useRefreshAll() {
  const qc = useQueryClient()
  return () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ['list'] }),
      qc.invalidateQueries({ queryKey: ['policy'] }),
      qc.invalidateQueries({ queryKey: ['trash'] }),
      qc.invalidateQueries({ queryKey: ['favorites'] }),
      qc.invalidateQueries({ queryKey: ['recent'] }),
    ])
}

async function restore(id: string) {
  return unwrap(await api.POST('/v1/trash/{id}/restore', { params: { path: { id } } }))
}

/** Moves to the trash, with an Undo on the toast. */
export function useMoveToTrash() {
  const refresh = useRefreshAll()
  return useMutation({
    mutationFn: async (path: string) => unwrap(await api.POST('/v1/fs/delete', { body: { path } })),
    onSuccess: async (item, path) => {
      await refresh()
      toast.success(`Moved “${baseName(path)}” to trash`, {
        action: {
          label: 'Undo',
          onClick: () =>
            void restore((item as TrashItem).id).then(
              () => refresh(),
              (err) => toast.error(errorMessage(err)),
            ),
        },
      })
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}

/** Moves several items to the trash, with one Undo for all of them. */
export function useTrashMany() {
  const refresh = useRefreshAll()
  return useMutation({
    mutationFn: async (paths: string[]) => {
      const done: TrashItem[] = []
      for (const path of paths) {
        try {
          done.push(unwrap(await api.POST('/v1/fs/delete', { body: { path } })) as TrashItem)
        } catch (err) {
          toast.error(`Couldn’t move “${baseName(path)}” to trash: ${errorMessage(err)}`)
        }
      }
      return done
    },
    onSuccess: async (done) => {
      await refresh()
      if (!done.length) return
      toast.success(done.length === 1 ? `Moved “${done[0].name}” to trash` : `Moved ${done.length} items to trash`, {
        action: {
          label: 'Undo',
          onClick: () =>
            void Promise.all(done.map((t) => restore(t.id))).then(
              () => refresh(),
              (err) => toast.error(errorMessage(err)),
            ),
        },
      })
    },
  })
}

export function useRestore() {
  const refresh = useRefreshAll()
  return useMutation({
    mutationFn: (item: TrashItem) => restore(item.id),
    onSuccess: async (_, item) => {
      await refresh()
      toast.success(`Restored “${item.name}” to ${item.path.slice(0, item.path.lastIndexOf('/')) || '/'}`)
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}

export function usePurge() {
  const refresh = useRefreshAll()
  return useMutation({
    mutationFn: async (item: TrashItem) =>
      unwrap(await api.DELETE('/v1/trash/{id}', { params: { path: { id: item.id } } })),
    onSuccess: async (_, item) => {
      await refresh()
      toast.success(`Deleted “${item.name}” for good`)
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}

export function useEmptyTrash() {
  const refresh = useRefreshAll()
  return useMutation({
    mutationFn: async () => unwrap(await api.DELETE('/v1/trash')),
    onSuccess: async (r) => {
      await refresh()
      toast.success(`Deleted ${r.purged} ${r.purged === 1 ? 'item' : 'items'} for good`)
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}
