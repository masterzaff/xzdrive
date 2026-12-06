import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import {
  ChevronRight,
  ClipboardPaste,
  Copy,
  Download,
  EllipsisVertical,
  File,
  FileArchive,
  FileCode,
  FileImage,
  FileMusic,
  FilePlay,
  FileText,
  Folder,
  FolderInput,
  FolderOpen,
  FolderPlus,
  LayoutGrid,
  List as ListIcon,
  Lock,
  RotateCw,
  Scissors,
  ShieldCheck,
  Star,
  Trash,
  TriangleAlert,
  X,
} from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import { useEffect, useEffectEvent, useMemo, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { toast } from 'sonner'
import { API_URL, api, errorMessage, unwrap, type Entry } from '../api/client'
import { BulkMenuItems } from '../components/BulkMenu'
import { useBulkActions } from '../lib/bulk'
import { EntryMenuItems } from '../components/EntryMenu'
import { MountIcon } from '../components/Nav'
import { openFile } from '../lib/actions'
import { clearClip, useClip } from '../lib/clipboard'
import { useConverting, type ConvertState } from '../lib/jobs'
import { ConvertBadge } from '../components/ConvertBadge'
import { useOpenDialog, type DuplicateGroup } from '../lib/dialogs'
import { setDragPaths, useDropTarget } from '../lib/dnd'
import { useMarquee } from '../lib/marquee'
import { fromDrop } from '../lib/folderdrop'
import { crumbs, formatDate, formatShortDate, formatSize } from '../lib/format'
import { useList, useMounts, useStatus } from '../lib/hooks'
import { menuContentCls } from '../lib/styles'
import { useTransfer, useUploadFiles } from '../lib/transfer'
import { Button, IconButton, Spinner } from '../lib/ui'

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

const EMPTY: ReadonlySet<string> = new Set()

interface Mods {
  shiftKey: boolean
  ctrlKey: boolean
  metaKey: boolean
}

/** Keyboard shortcuts apply only when nothing else has the keyboard. */
function shortcutsBlocked(ev: KeyboardEvent) {
  const t = ev.target as HTMLElement | null
  if (t?.closest('input, textarea, select, [contenteditable="true"]')) return true
  return !!document.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"]')
}

export function FilesPage({ path }: { path: string }) {
  const navigate = useNavigate()
  const openDialog = useOpenDialog()
  const locked = useStatus().data?.encryption !== 'unlocked'
  const mounts = useMounts()
  const upload = useUploadFiles()
  const transfer = useTransfer()
  const clip = useClip()
  const converting = useConverting()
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
  const atRoot = path === '/'

  // Selection belongs to the folder it was made in.
  const [selState, setSelState] = useState<{ path: string; set: ReadonlySet<string> }>({ path, set: EMPTY })
  const sel = selState.path === path ? selState.set : EMPTY
  const setSel = (set: ReadonlySet<string>) => setSelState({ path, set })
  const anchor = useRef<string | null>(null)
  const selected = useMemo(() => {
    const seen = new Set<string>()
    return entries.filter((e) => sel.has(e.path) && !seen.has(e.path) && seen.add(e.path))
  }, [entries, sel])
  const bulk = useBulkActions(selected)

  const select = (e: Entry, m: Mods) => {
    if (atRoot) return setSel(new Set([e.path]))
    const extend = m.ctrlKey || m.metaKey
    if (m.shiftKey && anchor.current) {
      const a = entries.findIndex((x) => x.path === anchor.current)
      const i = entries.findIndex((x) => x.path === e.path)
      if (a >= 0 && i >= 0) {
        const range = entries.slice(Math.min(a, i), Math.max(a, i) + 1).map((x) => x.path)
        return setSel(new Set(extend ? [...sel, ...range] : range))
      }
    }
    anchor.current = e.path
    if (extend) {
      const next = new Set(sel)
      if (!next.delete(e.path)) next.add(e.path)
      setSel(next)
    } else setSel(new Set([e.path]))
  }
  const toggle = (e: Entry) => select(e, { ctrlKey: true, metaKey: false, shiftKey: false })

  // Rubber-band selection from empty space; with a modifier it adds to what
  // was selected when the drag began.
  const scroller = useRef<HTMLDivElement>(null)
  const marqueeBase = useRef<ReadonlySet<string>>(EMPTY)
  const marquee = useMarquee(scroller, {
    enabled: !atRoot,
    onStart: (additive) => {
      marqueeBase.current = additive ? sel : EMPTY
    },
    onSelect: (keys) => setSel(new Set([...marqueeBase.current, ...keys])),
  })

  const open = (e: Entry) => {
    if (e.isDir) navigate({ to: '/files/$', params: { _splat: toSplat(e.path) } })
    else if (!(e.encrypted && locked)) openFile(e.path, false)
  }
  const paste = () => {
    if (!clip.paths.length || atRoot) return
    if (clip.mode === 'copy') void transfer(clip.paths, path, { copy: true })
    else void transfer(clip.paths, path).then(clearClip)
  }
  const startDrag = (e: Entry, ev: DragEvent) => {
    const paths = sel.has(e.path) ? selected.map((x) => x.path) : [e.path]
    if (!sel.has(e.path)) setSel(new Set([e.path]))
    setDragPaths(ev, paths)
  }
  const dropInto = (dir: string) => (paths: string[], copy: boolean) => {
    if (!paths.includes(dir)) void transfer(paths, dir, { copy })
  }
  const uploadDrop = (dir: string) => (ev: DragEvent) => void fromDrop(ev.dataTransfer).then((picked) => upload(dir, picked))

  // Keyboard shortcuts; the handler sees the latest render's values.
  const onKey = useEffectEvent((ev: KeyboardEvent) => {
    if (shortcutsBlocked(ev) || atRoot) return
    const mod = ev.ctrlKey || ev.metaKey
    const k = ev.key.toLowerCase()
    if (k === 'escape' && sel.size) setSel(EMPTY)
    else if (mod && k === 'a') setSel(new Set(entries.map((e) => e.path)))
    else if (mod && k === 'x' && selected.length) bulk.cut()
    else if (mod && k === 'c' && selected.length) bulk.copy()
    else if (mod && k === 'v' && clip.paths.length) paste()
    else if ((k === 'delete' || (ev.metaKey && k === 'backspace')) && selected.length) bulk.trash()
    else if (k === 'f2' && selected.length === 1) openDialog({ kind: 'rename', entry: selected[0] })
    else return
    ev.preventDefault()
  })
  useEffect(() => {
    const h = (ev: KeyboardEvent) => onKey(ev)
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [])

  const duplicates = useMemo(() => {
    const groups = new Map<string, DuplicateGroup>()
    for (const e of entries) {
      if (!e.duplicate) continue
      const k = `${e.isDir}:${e.name}`
      const g = groups.get(k) ?? { name: e.name, isDir: e.isDir, count: 0 }
      g.count++
      groups.set(k, g)
    }
    return [...groups.values()]
  }, [entries])

  const mountType = (name: string) => mounts.data?.find((m) => m.name === name)?.type ?? 'local'
  const cutSet = new Set(clip.mode === 'cut' ? clip.paths : [])
  const itemProps = (e: Entry) => ({
    entry: e,
    converting: converting.get(e.path),
    selected: sel.has(e.path),
    multi: sel.size > 1 && sel.has(e.path),
    selection: selected,
    cut: cutSet.has(e.path),
    locked,
    atRoot,
    onSelect: (m: Mods) => select(e, m),
    onToggle: () => toggle(e),
    onOpen: () => open(e),
    onDragStart: (ev: DragEvent) => startDrag(e, ev),
    onDropPaths: e.isDir && !atRoot ? dropInto(e.path) : undefined,
    onDropFiles: e.isDir && !atRoot ? uploadDrop(e.path) : undefined,
  })

  return (
    <div
      ref={scroller}
      className="relative min-h-0 flex-1 overflow-y-auto"
      {...marquee.handlers}
      onClick={() => {
        if (!marquee.consumeClick()) setSel(EMPTY)
      }}
      onDragEnter={(ev) => {
        if (atRoot || !ev.dataTransfer.types.includes('Files')) return
        ev.preventDefault()
        setDragging((n) => n + 1)
      }}
      onDragLeave={(ev) => {
        if (ev.dataTransfer.types.includes('Files')) setDragging((n) => Math.max(0, n - 1))
      }}
      onDragOver={(ev) => {
        if (!atRoot && ev.dataTransfer.types.includes('Files')) ev.preventDefault()
      }}
      onDrop={(ev) => {
        if (atRoot || !ev.dataTransfer.types.includes('Files')) return
        ev.preventDefault()
        setDragging(0)
        uploadDrop(path)(ev)
      }}
    >
      {marquee.box && (
        <div
          aria-hidden
          className="pointer-events-none absolute z-20 rounded-sm border border-fg/50 bg-fg/10"
          style={marquee.box}
        />
      )}
      {dragging > 0 && (
        <div className="pointer-events-none absolute inset-3 z-20 flex items-center justify-center rounded-lg border-2 border-dashed border-fg bg-surface/80 text-sm font-medium backdrop-blur-sm">
          Drop to upload to {path.slice(path.lastIndexOf('/') + 1)}
        </div>
      )}
      <div className={`mx-auto max-w-6xl px-4 pt-6 sm:px-6 ${selected.length && !atRoot ? 'pb-28' : 'pb-10'}`}>
        <Breadcrumbs path={path} onDropPaths={(dir) => dropInto(dir)} />
        <div className="mt-2 mb-4 flex flex-wrap items-center gap-3">
          <h1 className="min-w-0 truncate text-2xl font-semibold tracking-tight">
            {atRoot ? 'All drives' : path.slice(path.lastIndexOf('/') + 1)}
          </h1>
          {!atRoot && <PolicyChip path={path} />}
          <div className="flex-1" />
          {!atRoot && clip.paths.length > 0 && (
            <span className="flex items-center gap-1">
              <Button variant="plain" onClick={(ev) => { ev.stopPropagation(); paste() }}>
                <ClipboardPaste className="size-4" />
                Paste {clip.paths.length === 1 ? 'here' : `${clip.paths.length} items`}
              </Button>
              <IconButton label={clip.mode === 'cut' ? 'Clear cut items' : 'Clear copied items'} onClick={(ev) => { ev.stopPropagation(); clearClip() }}>
                <X className="size-4" />
              </IconButton>
            </span>
          )}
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

        {duplicates.length > 0 && (
          <div className="mb-4 flex flex-wrap items-center gap-3 rounded-lg border border-warn-line bg-warn-soft px-4 py-3 text-sm">
            <TriangleAlert className="size-4 shrink-0" aria-hidden />
            <span className="min-w-0 flex-1">
              {duplicates.length === 1
                ? `“${duplicates[0].name}” is used by ${duplicates[0].count} items in this folder.`
                : `${duplicates.length} names are used more than once in this folder.`}{' '}
              <span className="text-muted">Their path is ambiguous until resolved.</span>
            </span>
            <Button
              variant="plain"
              onClick={(ev) => {
                ev.stopPropagation()
                openDialog({ kind: 'duplicates', dir: path, groups: duplicates })
              }}
            >
              Resolve…
            </Button>
          </div>
        )}

        {selected.length > 0 && !atRoot && <BulkBar actions={bulk} onClear={() => setSel(EMPTY)} />}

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
            {entries.map((e, i) => (
              <Tile key={e.duplicate ? `${e.path}#${i}` : e.path} {...itemProps(e)} />
            ))}
          </ul>
        )}
        {entries.length > 0 && (view === 'list' || atRoot) && (
          <div className="overflow-hidden rounded-lg border border-line">
            <table className="w-full table-fixed border-collapse text-left text-sm">
              <thead className="bg-sunken text-xs text-muted">
                <tr>
                  {!atRoot && (
                    <th className="w-10 border-b border-line pl-4">
                      <Check
                        label="Select all"
                        checked={selected.length > 0 && selected.length === new Set(entries.map((e) => e.path)).size}
                        partial={selected.length > 0}
                        onChange={(on) => setSel(on ? new Set(entries.map((e) => e.path)) : EMPTY)}
                      />
                    </th>
                  )}
                  <th className={`h-9 border-b border-line font-medium ${atRoot ? 'px-4' : 'px-3'}`}>Name</th>
                  <th className="hidden w-36 border-b border-line px-3 font-medium sm:table-cell">Modified</th>
                  <th className="w-24 border-b border-line px-3 text-right font-medium">Size</th>
                  <th className="w-12 border-b border-line" aria-label="Actions" />
                </tr>
              </thead>
              <tbody>
                {entries.map((e, i) => (
                  <Row
                    key={e.duplicate ? `${e.path}#${i}` : e.path}
                    {...itemProps(e)}
                    icon={atRoot ? <MountIcon type={mountType(e.name)} className="size-4 shrink-0 text-muted" /> : <EntryIcon entry={e} />}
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

function BulkBar({ actions: a, onClear }: { actions: ReturnType<typeof useBulkActions>; onClear: () => void }) {
  const btn = 'inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm hover:bg-hover disabled:opacity-40'
  return (
    // Floats over the page so selecting never shifts the list; centred on
    // the content area (the sidebar is w-60 from md up).
    <div
      role="toolbar"
      aria-label="Selection"
      className="fixed bottom-6 left-1/2 z-30 flex max-w-[calc(100vw-2rem)] -translate-x-1/2 flex-wrap items-center justify-center gap-1 rounded-xl border border-line bg-surface px-2 py-1.5 shadow-pop md:left-[calc(50%+7.5rem)] md:max-w-[calc(100vw-17rem)]"
      onClick={(ev) => ev.stopPropagation()}
    >
      <IconButton label="Clear selection" onClick={onClear}>
        <X className="size-4" />
      </IconButton>
      <span className="mr-2 text-sm font-medium">{a.count} selected</span>
      <button className={btn} disabled={!a.fileCount} onClick={a.download}>
        <Download className="size-4 text-muted" /> Download
      </button>
      <button className={btn} onClick={a.moveTo}>
        <FolderInput className="size-4 text-muted" /> Move to…
      </button>
      <button className={btn} onClick={a.cut} title="Ctrl+X">
        <Scissors className="size-4 text-muted" /> Cut
      </button>
      <button className={btn} onClick={a.copy} title="Ctrl+C">
        <Copy className="size-4 text-muted" /> Copy
      </button>
      <button className={btn} disabled={a.locked} onClick={a.convert} title={a.locked ? 'Unlock encryption first' : undefined}>
        <ShieldCheck className="size-4 text-muted" /> Encryption…
      </button>
      <button className={btn} onClick={() => void a.star()}>
        <Star className="size-4 text-muted" /> {a.allStarred ? 'Unstar' : 'Star'}
      </button>
      <button className={`${btn} text-danger`} onClick={a.trash} title="Delete">
        <Trash className="size-4" /> Trash
      </button>
    </div>
  )
}

/** A checkbox that doesn't select the row it sits in. */
function Check({ label, checked, partial, onChange, className = '' }: {
  label: string
  checked: boolean
  partial?: boolean
  onChange: (on: boolean) => void
  className?: string
}) {
  return (
    <input
      type="checkbox"
      aria-label={label}
      checked={checked}
      ref={(el) => {
        if (el) el.indeterminate = !checked && !!partial
      }}
      onChange={(ev) => onChange(ev.target.checked)}
      onClick={(ev) => ev.stopPropagation()}
      onDoubleClick={(ev) => ev.stopPropagation()}
      className={`size-4 cursor-pointer accent-fg ${className}`}
    />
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

function Breadcrumbs({ path, onDropPaths }: { path: string; onDropPaths: (dir: string) => (paths: string[], copy: boolean) => void }) {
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
          <Crumb path={c.path} name={c.name} current={i === parts.length - 1} onDropPaths={onDropPaths(c.path)} />
        </span>
      ))}
    </nav>
  )
}

function Crumb({ path, name, current, onDropPaths }: { path: string; name: string; current: boolean; onDropPaths?: (paths: string[], copy: boolean) => void }) {
  // Every crumb but the folder you're in takes drops.
  const drop = useDropTarget({ onPaths: onDropPaths ?? (() => {}), disabled: current || !onDropPaths })
  return (
    <Link
      to="/files/$"
      params={{ _splat: toSplat(path) }}
      {...drop.props}
      className={`truncate rounded px-1 -mx-1 hover:text-fg ${current ? 'text-fg' : ''} ${drop.over ? 'bg-selected text-fg ring-1 ring-fg' : ''}`}
    >
      {name}
    </Link>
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

interface ItemProps {
  entry: Entry
  icon?: ReactNode
  selected: boolean
  /** Part of a selection of several (menus act on all of them). */
  multi: boolean
  selection: Entry[]
  cut: boolean
  converting?: ConvertState
  locked: boolean
  atRoot: boolean
  onSelect: (m: Mods) => void
  onToggle: () => void
  onOpen: () => void
  onDragStart: (ev: DragEvent) => void
  onDropPaths?: (paths: string[], copy: boolean) => void
  onDropFiles?: (ev: DragEvent) => void
}

function Menu({ p, kind }: { p: ItemProps; kind: 'dropdown' | 'context' }) {
  return p.multi ? (
    <BulkMenuItems items={p.selection} kind={kind} />
  ) : (
    <EntryMenuItems entry={p.entry} kind={kind} onOpen={p.onOpen} locked={p.locked} />
  )
}

/** Click, keyboard, drag and drop wiring shared by rows and tiles. */
function useItem(p: ItemProps) {
  const drop = useDropTarget({
    onPaths: p.onDropPaths ?? (() => {}),
    onFiles: p.onDropFiles,
    disabled: !p.onDropPaths,
  })
  return {
    over: drop.over,
    props: {
      ...drop.props,
      'data-item': p.entry.path,
      'aria-selected': p.selected,
      tabIndex: 0,
      draggable: !p.atRoot,
      onDragStart: p.onDragStart,
      onClick: (ev: React.MouseEvent) => {
        ev.stopPropagation()
        p.onSelect(ev)
      },
      onDoubleClick: p.onOpen,
      onKeyDown: (ev: React.KeyboardEvent) => {
        if (ev.key === 'Enter') p.onOpen()
        else if (ev.key === ' ') {
          ev.preventDefault()
          p.onToggle()
        }
      },
    },
  }
}

function Row(p: ItemProps) {
  const { entry: e, icon, selected, locked, atRoot } = p
  const item = useItem(p)
  const cell = 'h-11 border-b border-line px-3 group-last:border-b-0'
  const bg = item.over ? 'bg-selected outline outline-1 -outline-offset-1 outline-fg' : selected ? 'bg-selected' : 'hover:bg-hover'
  return (
    <ContextMenu.Root onOpenChange={(o) => o && !selected && p.onSelect({ ctrlKey: false, metaKey: false, shiftKey: false })}>
      <ContextMenu.Trigger asChild>
        <tr className={`group cursor-default select-none ${bg} ${p.cut ? 'opacity-50' : ''}`} {...item.props}>
          {!atRoot && (
            <td className={`${cell} w-10 pl-4`}>
              <Check
                label={`Select ${e.name}`}
                checked={selected}
                onChange={p.onToggle}
                className={selected ? '' : 'opacity-0 group-hover:opacity-100 focus:opacity-100'}
              />
            </td>
          )}
          <td className={`${cell} ${atRoot ? 'pl-4' : ''}`}>
            <span className="flex min-w-0 items-center gap-3">
              {icon}
              <span className="truncate">{e.name}</span>
              {e.encrypted && !p.converting && (
                <Lock className={`size-3.5 shrink-0 ${locked ? 'text-muted' : 'text-enc'}`} aria-label="Encrypted on the provider" />
              )}
              {p.converting && <ConvertBadge s={p.converting} />}
              {e.duplicate && (
                <span className="shrink-0 rounded-full border border-warn-line bg-warn-soft px-2 text-xs leading-5">duplicate name</span>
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
          <td className={`${cell} hidden font-mono text-xs whitespace-nowrap text-muted sm:table-cell`} title={formatDate(e.modTime)}>
            {formatShortDate(e.modTime)}
          </td>
          <td className={`${cell} text-right font-mono text-xs text-muted`}>{e.isDir ? '—' : formatSize(e.size)}</td>
          <td className={`${cell} text-right`}>
            <DropdownMenu.Root onOpenChange={(o) => o && !selected && p.onSelect({ ctrlKey: false, metaKey: false, shiftKey: false })}>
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
                  <Menu p={p} kind="dropdown" />
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>
          </td>
        </tr>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className={menuContentCls}>
          <Menu p={p} kind="context" />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

/** Grid card: a preview for images (when it can be read), else the file icon. */
function Tile(p: ItemProps) {
  const { entry: e, selected, locked } = p
  const item = useItem(p)
  const [broken, setBroken] = useState(false)
  const preview = !e.isDir && IMAGE_RE.test(e.name) && !(e.encrypted && locked) && !broken
  return (
    <ContextMenu.Root onOpenChange={(o) => o && !selected && p.onSelect({ ctrlKey: false, metaKey: false, shiftKey: false })}>
      <ContextMenu.Trigger asChild>
        <li
          className={`group relative flex cursor-default flex-col overflow-hidden rounded-lg border select-none ${
            item.over ? 'border-fg bg-selected ring-1 ring-fg' : selected ? 'border-fg bg-selected' : 'border-line hover:bg-hover'
          } ${p.cut ? 'opacity-50' : ''}`}
          {...item.props}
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
          <Check
            label={`Select ${e.name}`}
            checked={selected}
            onChange={p.onToggle}
            className={`absolute top-2 left-2 ${selected ? '' : 'opacity-0 group-hover:opacity-100 focus:opacity-100'}`}
          />
          <div className="flex items-center gap-1.5 px-2.5 py-2 text-sm">
            <span className="min-w-0 flex-1 truncate" title={e.name}>
              {e.name}
            </span>
            {e.duplicate && <TriangleAlert className="size-3.5 shrink-0" aria-label="Duplicate name" />}
            {p.converting ? (
              <ConvertBadge s={p.converting} compact={p.converting.pct == null} />
            ) : (
              e.encrypted && (
                <Lock className={`size-3.5 shrink-0 ${locked ? 'text-muted' : 'text-enc'}`} aria-label="Encrypted on the provider" />
              )
            )}
          </div>
          <DropdownMenu.Root onOpenChange={(o) => o && !selected && p.onSelect({ ctrlKey: false, metaKey: false, shiftKey: false })}>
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
                <Menu p={p} kind="dropdown" />
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </li>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className={menuContentCls}>
          <Menu p={p} kind="context" />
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
        <p>This folder is empty. Drop files or folders here, or use New → Upload.</p>
      )}
    </div>
  )
}
