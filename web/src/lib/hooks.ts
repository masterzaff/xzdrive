import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '../api/client'

/** Refetch everything after auth/lock changes (status, listings). */
export function useInvalidateStatus() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries()
}

export function useStatus() {
  return useQuery({
    queryKey: ['status'],
    queryFn: async () => unwrap(await api.GET('/v1/status')),
    retry: false,
    // While the server is unreachable, keep checking so the app comes back
    // by itself.
    refetchInterval: (q) => (q.state.status === 'error' ? 4000 : false),
    refetchIntervalInBackground: true,
  })
}

export function useMounts() {
  return useQuery({
    queryKey: ['mounts'],
    queryFn: async () => unwrap(await api.GET('/v1/mounts')),
  })
}

// Folders shown from an older listing, and how many times each was asked
// again since.
const staleTries = new Map<string, number>()

/**
 * A folder's entries; shared by the file list and the sidebar tree. When the
 * server answers with an older listing while it fetches a new one, ask again
 * a little later (backing off, a few times).
 */
export function useList(path: string, enabled = true) {
  const qc = useQueryClient()
  return useQuery({
    queryKey: ['list', path],
    queryFn: async () => {
      const res = unwrap(await api.GET('/v1/fs/list', { params: { query: { path } } }))
      const n = staleTries.get(path) ?? 0
      if (res.stale && n < 4) {
        staleTries.set(path, n + 1)
        setTimeout(() => void qc.invalidateQueries({ queryKey: ['list', path], exact: true }), 1500 * 2 ** n)
      } else {
        staleTries.delete(path)
      }
      return res.entries
    },
    enabled,
  })
}
