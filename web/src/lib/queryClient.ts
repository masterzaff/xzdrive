import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { isNetworkError } from '../api/client'

// A 401/423 anywhere means the session ended or encryption locked, and a
// network failure may mean the server went away: refresh the status so the
// shell shows the login screen, the unlock banner or the offline notice.
let offline = false

function onError(err: unknown, key?: readonly unknown[]) {
  if (isNetworkError(err)) offline = true
  // The status query paces its own retries while offline; re-running it from
  // its own failure would spin.
  if (key?.[0] === 'status') return
  const code = (err as { code?: string }).code
  if (code === 'unauthorized' || code === 'locked' || isNetworkError(err)) {
    if (!queryClient.isFetching({ queryKey: ['status'] })) void queryClient.invalidateQueries({ queryKey: ['status'] })
  }
}

export const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (err, query) => onError(err, query.queryKey),
    // Back online: whatever failed meanwhile loads again.
    onSuccess: (_data, query) => {
      if (offline && query.queryKey[0] === 'status') {
        offline = false
        void queryClient.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'status' })
      }
    },
  }),
  mutationCache: new MutationCache({ onError: (err) => onError(err) }),
  defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
})
