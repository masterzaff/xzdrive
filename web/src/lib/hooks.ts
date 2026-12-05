import { useQueryClient } from '@tanstack/react-query'

/** Refetch everything after auth/lock changes (status, listings). */
export function useInvalidateStatus() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries()
}
