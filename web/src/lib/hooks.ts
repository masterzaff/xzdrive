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
  })
}

export function useMounts() {
  return useQuery({
    queryKey: ['mounts'],
    queryFn: async () => unwrap(await api.GET('/v1/mounts')),
  })
}
