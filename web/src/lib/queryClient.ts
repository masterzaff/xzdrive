import { QueryCache, QueryClient } from '@tanstack/react-query'

// A 401/423 anywhere means the session ended or encryption locked: refresh
// the status so the shell shows the login screen or the unlock banner.
export const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (err) => {
      const code = (err as { code?: string }).code
      if (code === 'unauthorized' || code === 'locked') {
        queryClient.invalidateQueries({ queryKey: ['status'] })
      }
    },
  }),
  defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
})
