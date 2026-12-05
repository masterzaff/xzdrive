import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { crumbs, formatDate, formatSize } from '../lib/format'

export function FilesPage({ path }: { path: string }) {
  const list = useQuery({
    queryKey: ['list', path],
    queryFn: async () => unwrap(await api.GET('/v1/fs/list', { params: { query: { path } } })).entries,
  })

  return (
    <div className="mx-auto max-w-5xl p-4">
      <nav className="mb-4 flex flex-wrap items-center gap-1 text-sm text-neutral-500">
        <Link to="/files/$" params={{ _splat: '' }} className="hover:text-neutral-900 dark:hover:text-neutral-100">
          All drives
        </Link>
        {crumbs(path).map((c) => (
          <span key={c.path} className="flex items-center gap-1">
            <span>/</span>
            <Link
              to="/files/$"
              params={{ _splat: c.path.slice(1) }}
              className="hover:text-neutral-900 dark:hover:text-neutral-100"
            >
              {c.name}
            </Link>
          </span>
        ))}
      </nav>

      {list.isPending && <p className="text-neutral-500">Loading…</p>}
      {list.isError && <p className="text-red-600">Couldn't load this folder: {errorMessage(list.error)}</p>}
      {list.data && list.data.length === 0 && <p className="text-neutral-500">This folder is empty.</p>}
      {list.data && list.data.length > 0 && (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-neutral-200 text-neutral-500 dark:border-neutral-800">
            <tr>
              <th className="py-2 font-medium">Name</th>
              <th className="py-2 font-medium">Size</th>
              <th className="hidden py-2 font-medium sm:table-cell">Modified</th>
            </tr>
          </thead>
          <tbody>
            {list.data.map((e) => (
              <Row key={e.path} entry={e} />
            ))}
          </tbody>
        </table>
      )}
    </div>
  )
}

function Row({ entry: e }: { entry: Entry }) {
  return (
    <tr className="border-b border-neutral-100 dark:border-neutral-900">
      <td className="py-2">
        <span className="flex items-center gap-2">
          <span aria-hidden>{e.isDir ? '📁' : '📄'}</span>
          {e.isDir ? (
            <Link to="/files/$" params={{ _splat: e.path.slice(1) }} className="hover:underline">
              {e.name}
            </Link>
          ) : (
            <span>{e.name}</span>
          )}
          {e.encrypted && (
            <span title="Encrypted on the provider" className="text-xs text-emerald-600">
              🔒
            </span>
          )}
          {e.isDir && e.encryptPolicy != null && (
            <span className="rounded bg-neutral-100 px-1.5 text-xs text-neutral-600 dark:bg-neutral-800 dark:text-neutral-300">
              {e.encryptPolicy ? 'encrypts uploads' : 'plain uploads'}
            </span>
          )}
        </span>
      </td>
      <td className="py-2 tabular-nums">{e.isDir ? '' : formatSize(e.size)}</td>
      <td className="hidden py-2 sm:table-cell">{formatDate(e.modTime)}</td>
    </tr>
  )
}
