import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Search } from 'lucide-react'
import { api, errorMessage, unwrap } from '../api/client'
import { useOpenDialog } from '../lib/dialogs'
import { Spinner } from '../lib/ui'
import { SearchBox } from '../components/SearchBox'
import { EntryIcon } from './files'

const parentOf = (p: string) => p.slice(0, p.lastIndexOf('/')) || '/'

export function SearchPage({ q }: { q: string }) {
  const navigate = useNavigate()
  const query = q.trim()
  const res = useQuery({
    queryKey: ['search', query],
    queryFn: async () => unwrap(await api.GET('/v1/search', { params: { query: { q: query } } })),
    enabled: query !== '',
    placeholderData: keepPreviousData,
  })
  const hits = res.data?.results ?? []
  const files = hits.filter((h) => !h.isDir)
  const openDialog = useOpenDialog()

  return (
    <div className="mx-auto max-w-6xl px-4 pt-6 pb-10 sm:px-6">
      <div className="mb-4 sm:hidden">
        <SearchBox autoFocus />
      </div>
      <div className="mt-2 mb-6 flex flex-wrap items-center gap-3">
        <h1 className="min-w-0 truncate text-2xl font-semibold tracking-tight">{query ? `“${query}”` : 'Search'}</h1>
        {res.data && (
          <span className="text-sm text-muted">
            {hits.length}
            {res.data.truncated ? '+' : ''} {hits.length === 1 ? 'result' : 'results'}
          </span>
        )}
        {res.isFetching && <Spinner className="size-4 text-muted" />}
      </div>
      {res.data?.indexing && (
        <p className="mb-4 text-sm text-muted">Still indexing a drive for the first time; some results may be missing.</p>
      )}
      {!query && (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed border-line p-16 text-center text-sm text-muted">
          <Search className="size-8" aria-hidden />
          <p>Search file and folder names across all drives.</p>
        </div>
      )}
      {res.isError && <p className="rounded-lg border border-line p-6 text-sm text-danger">Search failed: {errorMessage(res.error)}</p>}
      {query && res.data && hits.length === 0 && (
        <p className="rounded-lg border border-dashed border-line p-16 text-center text-sm text-muted">Nothing matches “{query}”.</p>
      )}
      {hits.length > 0 && (
        <ul className="overflow-hidden rounded-lg border border-line">
          {hits.map((h) => {
            return (
              <li key={h.path} className="border-b border-line last:border-b-0">
                <button
                  className="flex w-full items-center gap-3 px-4 py-2.5 text-left text-sm hover:bg-hover"
                  onClick={() =>
                    h.isDir
                      ? navigate({ to: '/files/$', params: { _splat: h.path.slice(1) } })
                      : openDialog({ kind: 'preview', items: files, index: files.indexOf(h) })
                  }
                >
                  <EntryIcon entry={h} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{h.name}</span>
                    <span className="block truncate text-xs text-muted">{parentOf(h.path)}</span>
                  </span>
                </button>
              </li>
            )
          })}
        </ul>
      )}
      {res.data?.truncated && <p className="mt-3 text-sm text-muted">Showing the first {hits.length}. Type more to narrow it down.</p>}
    </div>
  )
}
