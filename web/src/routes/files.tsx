import { useQuery, useQueryClient } from '@tanstack/react-query'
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
  LayoutGrid,
  List as ListIcon,
  Lock,
  RotateCw,
  ShieldCheck,
} from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import { useMemo, useState } from 'react'
import { API_URL, api, errorMessage, unwrap, type Entry } from '../api/client'
import { EntryMenuItems } from '../components/EntryMenu'
import { MountIcon } from '../components/Nav'
import { openFile } from '../lib/actions'
import { useOpenDialog, useUploadFiles } from '../lib/dialogs'
import { crumbs, formatDate, formatSize } from '../lib/format'
import { useList, useMounts, useStatus } from '../lib/hooks'
import { menuContentCls } from '../lib/styles'
import { IconButton, Spinner } from '../lib/ui'
import { toast } from 'sonner'

const toSplat = (p: string) => p.slice(1)

type View = 'list' | 'grid'
const VIEW_KEY = 'xzd.view'
function loadView(): View {
  try {
    return localStorage.getItem(VIEW_KEY) === 'grid' ? 'grid' : 'list'
  } catch {
    return 'list'
  }
}

const IMAGE_RE = /\.(jpe?g|png|gif|webp)$/i

/** Server-made preview URL; the version makes the browser cache safe. */
function thumbUrl(e: Entry, size: number) {
  const q = new URLSearchParams({ path: e.path, size: String(size), v: e.version ?? '' })
  return `${API_URL}/v1/fs/thumb?${q}`
}

export function FilesPage({ path }: { path: string }) {
  const navigate = useNavigate()
  const openDialog = useOpenDialog()
  const locked = useStatus().data?.encryption !== 'unlocked'
  const mounts = useMounts()
  const [selected, setSelected] = useState<string | null>(null)
  const upload = useUploadFiles()
  const [dragging, setDragging] = useState(0)
  const [view, setViewState] = useState<View>(loadView)
  const setView = (v: View) => {
    setViewState(v)
    try {
      localStorage.setItem(VIEW_KEY, v)
    } catch {
      // private mode: the choice just isn't remembered
    }
  }

  const list = useList(path)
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
          <div className="flex rounded-md border border-line p-0.5" role="group" aria-label="View">
            {(['list', 'grid'] as const).map((v) => (
              <button
                key={v}
                aria-label={v === 'list' ? 'List view' : 'Grid view'}
                aria-pressed={view === v}
                title={v === 'list' ? 'List view' : 'Grid view'}
                onClick={(ev) => {
                  ev.stopPropagation()
                  setView(v)
                }}
                className={`inline-flex size-7 items-center justify-center rounded text-muted hover:text-fg ${view === v ? 'bg-hover text-fg' : ''}`}
              >
                {v === 'list' ? <ListIcon className="size-4" /> : <LayoutGrid className="size-4" />}
              </button>
            ))}
          </div>
        )}
        {!atRoot && <RefreshButton path={path} />}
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
        {entries.length > 0 && view === 'grid' && !atRoot && (
          <ul className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6">
            {entries.map((e) => (
              <Tile
                key={e.path}
                entry={e}
                selected={selected === e.path}
                locked={locked}
                onSelect={() => setSelected(e.path)}
                onOpen={() => open(e)}
              />
            ))}
          </ul>
        )}
        {entries.length > 0 && (view === 'list' || atRoot) && (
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

/** Asks the provider for this folder now instead of the server's cache. */
function RefreshButton({ path }: { path: string }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const refresh = async () => {
    setBusy(true)
    try {
      const { entries } = unwrap(await api.GET('/v1/fs/list', { params: { query: { path, refresh: true } } }))
      qc.setQueryData(['list', path], entries)
    } catch (err) {
      toast.error(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <IconButton
      label="Refresh from the provider"
      disabled={busy}
      onClick={(ev) => {
        ev.stopPropagation()
        void refresh()
      }}
    >
      <RotateCw className={`size-4 ${busy ? 'animate-spin' : ''}`} />
    </IconButton>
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

/** Grid card: a preview for images (when it can be read), else the file icon. */
function Tile({
  entry: e,
  selected,
  locked,
  onSelect,
  onOpen,
}: {
  entry: Entry
  selected: boolean
  locked: boolean
  onSelect: () => void
  onOpen: () => void
}) {
  const [broken, setBroken] = useState(false)
  const preview = !e.isDir && IMAGE_RE.test(e.name) && !(e.encrypted && locked) && !broken
  return (
    <ContextMenu.Root onOpenChange={(o) => o && onSelect()}>
      <ContextMenu.Trigger asChild>
        <li
          className={`group relative flex cursor-default flex-col overflow-hidden rounded-lg border select-none ${
            selected ? 'border-fg bg-selected' : 'border-line hover:bg-hover'
          }`}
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
          <div className="flex aspect-[4/3] items-center justify-center overflow-hidden border-b border-line bg-sunken">
            {preview ? (
              <img
                src={thumbUrl(e, 256)}
                srcSet={`${thumbUrl(e, 256)} 1x, ${thumbUrl(e, 512)} 2x`}
                alt=""
                loading="lazy"
                draggable={false}
                onError={() => setBroken(true)}
                className="size-full object-cover"
              />
            ) : (
              <EntryIcon entry={e} className="size-8" />
            )}
          </div>
          <div className="flex items-center gap-1.5 px-2.5 py-2 text-sm">
            <span className="min-w-0 flex-1 truncate" title={e.name}>
              {e.name}
            </span>
            {e.encrypted && (
              <Lock className={`size-3.5 shrink-0 ${locked ? 'text-muted' : 'text-enc'}`} aria-label="Encrypted on the provider" />
            )}
          </div>
          <DropdownMenu.Root onOpenChange={(o) => o && onSelect()}>
            <DropdownMenu.Trigger asChild>
              <button
                aria-label={`Actions for ${e.name}`}
                onClick={(ev) => ev.stopPropagation()}
                onDoubleClick={(ev) => ev.stopPropagation()}
                className="absolute top-1.5 right-1.5 rounded-md bg-surface/90 p-1 text-muted opacity-0 shadow-pop group-hover:opacity-100 hover:text-fg focus:opacity-100 data-[state=open]:opacity-100"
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
        </li>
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

export function EntryIcon({ entry, className = 'size-4' }: { entry: { name: string; isDir: boolean }; className?: string }) {
  const Icon = entry.isDir ? Folder : (KINDS.find(([re]) => re.test(entry.name))?.[1] ?? File)
  return <Icon className={`${className} shrink-0 text-muted`} aria-hidden />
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
