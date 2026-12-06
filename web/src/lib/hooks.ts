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

/** A folder's entries; shared by the file list and the sidebar tree. */
export function useList(path: string, enabled = true) {
  return useQuery({
    queryKey: ['list', path],
    queryFn: async () => unwrap(await api.GET('/v1/fs/list', { params: { query: { path } } })).entries,
    enabled,
  })
}
