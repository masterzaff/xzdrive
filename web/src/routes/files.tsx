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
import { MountIcon } from '../components/Nav'
import { openFile } from '../lib/actions'
import { useOpenDialog, useUploadFiles } from '../lib/dialogs'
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
  const upload = useUploadFiles()
  const [dragging, setDragging] = useState(0)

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
    <div
      className="relative min-h-0 flex-1 overflow-y-auto"
      onClick={() => setSelected(null)}
      onDragEnter={(ev) => {
        if (atRoot || !ev.dataTransfer.types.includes('Files')) return
        ev.preventDefault()
        setDragging((n) => n + 1)
      }}
      onDragLeave={() => setDragging((n) => Math.max(0, n - 1))}
      onDragOver={(ev) => {
        if (!atRoot && ev.dataTransfer.types.includes('Files')) ev.preventDefault()
      }}
      onDrop={(ev) => {
        if (atRoot) return
        ev.preventDefault()
        setDragging(0)
        // Folders show up as zero-size entries without a type; skip them.
        const files = Array.from(ev.dataTransfer.items)
          .filter((i) => i.kind === 'file' && !(i.webkitGetAsEntry?.()?.isDirectory ?? false))
          .map((i) => i.getAsFile())
          .filter((f): f is File => !!f)
        if (files.length) upload(path, files)
      }}
    >
      {dragging > 0 && (
        <div className="pointer-events-none absolute inset-3 z-20 flex items-center justify-center rounded-lg border-2 border-dashed border-fg bg-surface/80 text-sm font-medium backdrop-blur-sm">
          Drop to upload to {path.slice(path.lastIndexOf('/') + 1)}
        </div>
      )}
      <div className="mx-auto max-w-6xl px-4 pt-6 pb-10 sm:px-6">
      <Breadcrumbs path={path} />
      <div className="mt-2 mb-6 flex flex-wrap items-center gap-3">
        <h1 className="min-w-0 truncate text-2xl font-semibold tracking-tight">
          {atRoot ? 'All drives' : path.slice(path.lastIndexOf('/') + 1)}
        </h1>
        {!atRoot && <PolicyChip path={path} />}
        <div className="flex-1" />
        {!atRoot && (
          <IconButton label="New folder" onClick={(ev) => { ev.stopPropagation(); openDialog({ kind: 'mkdir', dir: path }) }}>
            <FolderPlus className="size-4" />
          </IconButton>
        )}
      </div>

        {list.isPending && (
          <div className="flex justify-center rounded-lg border border-line p-10 text-muted">
            <Spinner className="size-6" />
          </div>
        )}
        {list.isError && (
          <p className="rounded-lg border border-line p-6 text-sm text-danger">Couldn’t load this folder: {errorMessage(list.error)}</p>
        )}
        {list.data && entries.length === 0 && <Empty atRoot={atRoot} />}
        {entries.length > 0 && (
          <div className="overflow-hidden rounded-lg border border-line">
          <table className="w-full table-fixed border-collapse text-left text-sm">
            <thead className="bg-sunken text-xs text-muted">
              <tr>
                <th className="h-9 border-b border-line px-4 font-medium">Name</th>
                <th className="hidden w-44 border-b border-line px-3 font-medium sm:table-cell">Modified</th>
                <th className="w-24 border-b border-line px-3 text-right font-medium">Size</th>
                <th className="w-12 border-b border-line" aria-label="Actions" />
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <Row
                  key={e.path}
                  entry={e}
                  icon={atRoot ? <MountIcon type={mountType(e.name)} className="size-4 shrink-0 text-muted" /> : <EntryIcon entry={e} />}
                  selected={selected === e.path}
                  locked={locked}
                  onSelect={() => setSelected(e.path)}
                  onOpen={() => open(e)}
                />
              ))}
            </tbody>
          </table>
          </div>
        )}
      </div>
    </div>
  )
}

function Breadcrumbs({ path }: { path: string }) {
  const parts = crumbs(path)
  if (!parts.length) return <div className="h-5" />
  return (
    <nav aria-label="Folder path" className="flex min-w-0 flex-wrap items-center gap-1 text-sm text-muted">
      <Link to="/files/$" params={{ _splat: '' }} className="hover:text-fg">
        All drives
      </Link>
      {parts.map((c, i) => (
        <span key={c.path} className="flex min-w-0 items-center gap-1">
          <ChevronRight className="size-3.5 shrink-0" aria-hidden />
          <Link
            to="/files/$"
            params={{ _splat: toSplat(c.path) }}
            className={`truncate hover:text-fg ${i === parts.length - 1 ? 'text-fg' : ''}`}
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
  if (!policy.data) return null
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
    <span
      title={`New uploads here are ${encrypt ? 'encrypted' : 'stored plain'} (${why})`}
      className={`inline-flex h-6 items-center gap-1.5 rounded-full border px-2.5 text-xs font-medium ${
        encrypt ? 'border-transparent bg-enc-soft text-enc' : 'border-line text-muted'
      }`}
    >
      {encrypt ? <ShieldCheck className="size-3.5" /> : <File className="size-3.5" />}
      {encrypt ? 'Encrypts uploads' : 'Plain uploads'}
      <span className="font-normal opacity-70">· {why}</span>
    </span>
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
  const cell = 'h-11 border-b border-line px-3 group-last:border-b-0'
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
          <td className={`${cell} pl-4`}>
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
                  className={`shrink-0 rounded-full border px-2 text-xs leading-5 ${
                    e.encryptPolicy ? 'border-transparent bg-enc-soft text-enc' : 'border-line text-muted'
                  }`}
                >
                  {e.encryptPolicy ? 'encrypts uploads' : 'plain uploads'}
                </span>
              )}
            </span>
          </td>
          <td className={`${cell} hidden font-mono text-xs text-muted sm:table-cell`}>{formatDate(e.modTime)}</td>
          <td className={`${cell} text-right font-mono text-xs text-muted`}>{e.isDir ? '—' : formatSize(e.size)}</td>
          <td className={`${cell} text-right`}>
            <DropdownMenu.Root onOpenChange={(o) => o && onSelect()}>
              <DropdownMenu.Trigger asChild>
                <button
                  aria-label={`Actions for ${e.name}`}
                  onClick={(ev) => ev.stopPropagation()}
                  onDoubleClick={(ev) => ev.stopPropagation()}
                  className="rounded-md p-1.5 text-muted opacity-0 group-hover:opacity-100 hover:bg-hover focus:opacity-100 data-[state=open]:opacity-100"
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

export function EntryIcon({ entry }: { entry: { name: string; isDir: boolean } }) {
  if (entry.isDir) return <Folder className="size-4 shrink-0 text-muted" aria-hidden />
  const Icon = KINDS.find(([re]) => re.test(entry.name))?.[1] ?? File
  return <Icon className="size-4 shrink-0 text-muted" aria-hidden />
}

function Empty({ atRoot }: { atRoot: boolean }) {
  const open = useOpenDialog()
  return (
    <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed border-line p-16 text-center text-sm text-muted">
      <FolderOpen className="size-8" aria-hidden />
      {atRoot ? (
        <>
          <p>No drives yet.</p>
          <button className="font-medium text-fg underline-offset-4 hover:underline" onClick={() => open({ kind: 'addDrive' })}>
            Add a drive
          </button>
        </>
      ) : (
        <p>This folder is empty. Drop files here or use New → Upload files.</p>
      )}
    </div>
  )
}
