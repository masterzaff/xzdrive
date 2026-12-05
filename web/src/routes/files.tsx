import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import {
  ChevronRight,
  EllipsisVertical,
  File,
  FileArchive,
  FileCode,
  FileImage,
  FileMusic,
  FilePlay,
  FileText,
  Folder,
  FolderOpen,
  FolderPlus,
  Lock,
  ShieldCheck,
} from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import { useMemo, useState } from 'react'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { EntryMenuItems } from '../components/EntryMenu'
import { MountIcon } from '../components/Sidebar'
import { openFile } from '../lib/actions'
import { useOpenDialog } from '../lib/dialogs'
import { crumbs, formatDate, formatSize } from '../lib/format'
import { useMounts, useStatus } from '../lib/hooks'
import { menuContentCls } from '../lib/styles'
import { IconButton, Spinner } from '../lib/ui'

const toSplat = (p: string) => p.slice(1)

export function FilesPage({ path }: { path: string }) {
  const navigate = useNavigate()
  const openDialog = useOpenDialog()
  const locked = useStatus().data?.encryption !== 'unlocked'
  const mounts = useMounts()
  const [selected, setSelected] = useState<string | null>(null)

  const list = useQuery({
    queryKey: ['list', path],
    queryFn: async () => unwrap(await api.GET('/v1/fs/list', { params: { query: { path } } })).entries,
  })
  const entries = useMemo(
    () =>
      [...(list.data ?? [])].sort(
        (a, b) => Number(b.isDir) - Number(a.isDir) || a.name.localeCompare(b.name, undefined, { numeric: true }),
      ),
    [list.data],
  )

  const open = (e: Entry) => {
    if (e.isDir) navigate({ to: '/files/$', params: { _splat: toSplat(e.path) } })
    else if (!(e.encrypted && locked)) openFile(e.path, false)
  }
  const atRoot = path === '/'
  const mountType = (name: string) => mounts.data?.find((m) => m.name === name)?.type ?? 'local'

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex items-center gap-2 px-4 pt-4 pb-2 md:px-6">
        <Breadcrumbs path={path} />
        {!atRoot && (
          <IconButton label="New folder" className="md:hidden" onClick={() => openDialog({ kind: 'mkdir', dir: path })}>
            <FolderPlus className="size-5" />
          </IconButton>
        )}
      </div>
      {!atRoot && <PolicyChip path={path} />}

      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-4 md:px-4" onClick={() => setSelected(null)}>
        {list.isPending && (
          <div className="flex justify-center p-10 text-muted">
            <Spinner className="size-6" />
          </div>
        )}
        {list.isError && (
          <p className="p-6 text-danger">Couldn’t load this folder: {errorMessage(list.error)}</p>
        )}
        {list.data && entries.length === 0 && <Empty atRoot={atRoot} />}
        {entries.length > 0 && (
          <table className="w-full table-fixed border-separate border-spacing-0 text-left text-sm">
            <thead className="sticky top-0 z-10 bg-surface text-muted">
              <tr>
                <th className="border-b border-line px-3 py-2 font-medium">Name</th>
                <th className="hidden w-48 border-b border-line px-3 py-2 font-medium sm:table-cell">Modified</th>
                <th className="w-24 border-b border-line px-3 py-2 font-medium">Size</th>
                <th className="w-12 border-b border-line" aria-label="Actions" />
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <Row
                  key={e.path}
                  entry={e}
                  icon={atRoot ? <MountIcon type={mountType(e.name)} className="size-5 text-muted" /> : <EntryIcon entry={e} />}
                  selected={selected === e.path}
                  locked={locked}
                  onSelect={() => setSelected(e.path)}
                  onOpen={() => open(e)}
                />
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  )
}

function Breadcrumbs({ path }: { path: string }) {
  const parts = crumbs(path)
  return (
    <nav aria-label="Folder path" className="flex min-w-0 flex-1 items-center gap-1 text-xl">
      <Link
        to="/files/$"
        params={{ _splat: '' }}
        className={`shrink-0 rounded-full px-3 py-1 hover:bg-hover ${parts.length ? 'text-muted' : ''}`}
      >
        All drives
      </Link>
      {parts.map((c, i) => (
        <span key={c.path} className="flex min-w-0 items-center gap-1">
          <ChevronRight className="size-5 shrink-0 text-muted" aria-hidden />
          <Link
            to="/files/$"
            params={{ _splat: toSplat(c.path) }}
            className={`truncate rounded-full px-3 py-1 hover:bg-hover ${i < parts.length - 1 ? 'text-muted' : ''}`}
          >
            {c.name}
          </Link>
        </span>
      ))}
    </nav>
  )
}

/** Says whether new uploads into this folder get encrypted, and why. */
function PolicyChip({ path }: { path: string }) {
  const policy = useQuery({
    queryKey: ['policy', path],
    queryFn: async () => unwrap(await api.GET('/v1/fs/policy', { params: { query: { path } } })),
  })
  if (!policy.data) return <div className="h-7" />
  const { encrypt, source, from } = policy.data
  const why =
    source === 'folder'
      ? from === path
        ? 'set on this folder'
        : `from ${from}`
      : source === 'mount'
        ? 'drive default'
        : 'default'
  return (
    <div className="px-4 pb-2 md:px-6">
      <span
        className={`inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs ${
          encrypt ? 'bg-enc-soft text-enc' : 'bg-sunken text-muted'
        }`}
      >
        {encrypt ? <ShieldCheck className="size-3.5" /> : <File className="size-3.5" />}
        New uploads here are {encrypt ? 'encrypted' : 'stored plain'} · {why}
      </span>
    </div>
  )
}

function Row({
  entry: e,
  icon,
  selected,
  locked,
  onSelect,
  onOpen,
}: {
  entry: Entry
  icon: React.ReactNode
  selected: boolean
  locked: boolean
  onSelect: () => void
  onOpen: () => void
}) {
  const cell = 'border-b border-line px-3 py-2'
  const bg = selected ? 'bg-selected' : 'hover:bg-hover'
  return (
    <ContextMenu.Root onOpenChange={(o) => o && onSelect()}>
      <ContextMenu.Trigger asChild>
        <tr
          className={`group cursor-default select-none ${bg}`}
          aria-selected={selected}
          tabIndex={0}
          onClick={(ev) => {
            ev.stopPropagation()
            onSelect()
          }}
          onDoubleClick={onOpen}
          onKeyDown={(ev) => {
            if (ev.key === 'Enter') onOpen()
          }}
        >
          <td className={`${cell} rounded-l-lg`}>
            <span className="flex min-w-0 items-center gap-3">
              {icon}
              <span className="truncate">{e.name}</span>
              {e.encrypted && (
                <Lock
                  className={`size-3.5 shrink-0 ${locked ? 'text-muted' : 'text-enc'}`}
                  aria-label="Encrypted on the provider"
                />
              )}
              {e.isDir && e.encryptPolicy != null && (
                <span
                  className={`shrink-0 rounded-full px-2 py-0.5 text-xs ${
                    e.encryptPolicy ? 'bg-enc-soft text-enc' : 'bg-sunken text-muted'
                  }`}
                >
                  {e.encryptPolicy ? 'encrypts uploads' : 'plain uploads'}
                </span>
              )}
            </span>
          </td>
          <td className={`${cell} hidden text-muted sm:table-cell`}>{formatDate(e.modTime)}</td>
          <td className={`${cell} text-muted tabular-nums`}>{e.isDir ? '—' : formatSize(e.size)}</td>
          <td className={`${cell} rounded-r-lg text-right`}>
            <DropdownMenu.Root onOpenChange={(o) => o && onSelect()}>
              <DropdownMenu.Trigger asChild>
                <button
                  aria-label={`Actions for ${e.name}`}
                  onClick={(ev) => ev.stopPropagation()}
                  onDoubleClick={(ev) => ev.stopPropagation()}
                  className="rounded-full p-1.5 text-muted opacity-0 group-hover:opacity-100 hover:bg-hover focus:opacity-100 data-[state=open]:opacity-100"
                >
                  <EllipsisVertical className="size-4" />
                </button>
              </DropdownMenu.Trigger>
              <DropdownMenu.Portal>
                <DropdownMenu.Content className={menuContentCls} align="end">
                  <EntryMenuItems entry={e} kind="dropdown" onOpen={onOpen} locked={locked} />
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>
          </td>
        </tr>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className={menuContentCls}>
          <EntryMenuItems entry={e} kind="context" onOpen={onOpen} locked={locked} />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

const KINDS: [RegExp, typeof File][] = [
  [/\.(png|jpe?g|gif|webp|avif|heic|bmp|svg|tiff?)$/i, FileImage],
  [/\.(mp4|mkv|mov|webm|avi|m4v)$/i, FilePlay],
  [/\.(mp3|flac|wav|ogg|m4a|aac|opus)$/i, FileMusic],
  [/\.(zip|tar|gz|tgz|7z|rar|xz|zst)$/i, FileArchive],
  [/\.(js|ts|tsx|jsx|go|py|rs|c|h|cpp|java|json|ya?ml|toml|sh|html|css)$/i, FileCode],
  [/\.(txt|md|pdf|docx?|odt|rtf|csv)$/i, FileText],
]

function EntryIcon({ entry }: { entry: Entry }) {
  if (entry.isDir) return <Folder className="size-5 shrink-0 fill-current text-muted" aria-hidden />
  const Icon = KINDS.find(([re]) => re.test(entry.name))?.[1] ?? File
  return <Icon className="size-5 shrink-0 text-accent" aria-hidden />
}

function Empty({ atRoot }: { atRoot: boolean }) {
  const open = useOpenDialog()
  return (
    <div className="flex flex-col items-center gap-3 p-16 text-center text-muted">
      <FolderOpen className="size-12" aria-hidden />
      {atRoot ? (
        <>
          <p>No drives yet.</p>
          <button className="text-accent hover:underline" onClick={() => open({ kind: 'addDrive' })}>
            Add a drive
          </button>
        </>
      ) : (
        <p>This folder is empty.</p>
      )}
    </div>
  )
}
