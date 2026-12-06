import { Link, useLocation } from '@tanstack/react-router'
import { ChevronRight, Clock, Trash, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { useMemo, useState, type DragEvent, type ReactNode } from 'react'
import { useOpenDialog } from '../lib/dialogs'
import { currentDir } from '../lib/format'
import { useDropTarget } from '../lib/dnd'
import { fromDrop } from '../lib/folderdrop'
import { useList, useMounts } from '../lib/hooks'
import { useFavorites, useToggleFavorite } from '../lib/shortcuts'
import { dialogOverlayCls } from '../lib/styles'
import { useTransfer, useUploadFiles } from '../lib/transfer'
import { Spinner } from '../lib/ui'
import { EntryIcon } from '../routes/files'
import { MountIcon } from './Nav'

const toSplat = (p: string) => p.slice(1)
/** True when dir is p or inside it. */
const within = (p: string, dir: string) => dir === p || dir.startsWith(p + '/')

const rowCls =
  'flex h-8 min-w-0 items-center gap-2 rounded-md px-2 text-muted transition-colors hover:bg-hover hover:text-fg'
const activeCls = 'bg-hover font-medium text-fg'
const overCls = 'bg-selected text-fg ring-1 ring-fg'

/** Drop app items (move, or copy with Ctrl) or desktop files (upload) onto a folder. */
function useFolderDrop(path: string, onHover?: () => void) {
  const transfer = useTransfer()
  const upload = useUploadFiles()
  return useDropTarget({
    onPaths: (paths, copy) => {
      if (!paths.includes(path)) void transfer(paths, path, { copy })
    },
    onFiles: (ev: DragEvent) => void fromDrop(ev.dataTransfer).then((picked) => upload(path, picked)),
    onHover,
  })
}

/** Drives as a folder tree, favorites, recent and trash. */
export function Sidebar({ onNavigate }: { onNavigate?: () => void }) {
  const { pathname } = useLocation()
  const dir = currentDir(pathname)
  const mounts = useMounts()
  // Folders on the way to the current one are open unless the user closed
  // them; anything else is closed unless the user opened it.
  const [overrides, setOverrides] = useState<ReadonlyMap<string, boolean>>(() => new Map())
  const tree: TreeState = {
    dir,
    isOpen: (p) => overrides.get(p) ?? within(p, dir),
    toggle: (p) => setOverrides((m) => new Map(m).set(p, !(m.get(p) ?? within(p, dir)))),
    onNavigate,
  }

  return (
    <nav aria-label="Sidebar" className="flex h-full flex-col gap-6 overflow-y-auto px-3 py-4 text-sm">
      <Section title="Drives">
        {mounts.isPending && <Spinner className="m-2 size-4 text-muted" />}
        {mounts.data?.length === 0 && <p className="px-2 text-xs text-muted">No drives yet.</p>}
        <ul>
          {mounts.data?.map((m) => (
            <TreeNode
              key={m.name}
              path={'/' + m.name}
              name={m.name}
              depth={0}
              tree={tree}
              icon={<MountIcon type={m.type} className="size-4 shrink-0" />}
              offline={!m.available}
            />
          ))}
        </ul>
      </Section>
      <Favorites dir={dir} onNavigate={onNavigate} />
      <ul className="mt-auto space-y-0.5">
        <li>
          <NavLink to="/recent" icon={<Clock className="size-4 shrink-0" />} onNavigate={onNavigate}>
            Recent
          </NavLink>
        </li>
        <li>
          <NavLink to="/trash" icon={<Trash className="size-4 shrink-0" />} onNavigate={onNavigate}>
            Trash
          </NavLink>
        </li>
      </ul>
    </nav>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-1 px-2 text-xs font-medium text-muted">{title}</h2>
      {children}
    </section>
  )
}

function NavLink({ to, icon, children, onNavigate }: {
  to: '/recent' | '/trash'
  icon: ReactNode
  children: ReactNode
  onNavigate?: () => void
}) {
  return (
    <Link to={to} onClick={onNavigate} className={`${rowCls} data-[status=active]:bg-hover data-[status=active]:font-medium data-[status=active]:text-fg`}>
      {icon}
      {children}
    </Link>
  )
}

interface TreeState {
  dir: string
  isOpen: (path: string) => boolean
  toggle: (path: string) => void
  onNavigate?: () => void
}

function TreeNode({ path, name, depth, tree, icon, offline }: {
  path: string
  name: string
  depth: number
  tree: TreeState
  icon: ReactNode
  offline?: boolean
}) {
  const open = tree.isOpen(path) && !offline
  // Same query as the file list, so the open folder costs nothing extra.
  const list = useList(path, open)
  const folders = useMemo(
    () =>
      (list.data ?? [])
        .filter((e) => e.isDir)
        .sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true })),
    [list.data],
  )
  const leaf = offline || (list.data && folders.length === 0)
  const active = path === tree.dir
  // Hovering a drag over a closed folder springs it open.
  const drop = useFolderDrop(path, () => !open && !offline && tree.toggle(path))

  return (
    <li>
      <div
        {...drop.props}
        className={`${rowCls} pr-1 ${drop.over ? overCls : active ? activeCls : ''}`}
        style={{ paddingLeft: 4 + depth * 14 }}
      >
        <button
          type="button"
          aria-label={open ? `Collapse ${name}` : `Expand ${name}`}
          aria-expanded={open}
          tabIndex={leaf ? -1 : 0}
          onClick={() => tree.toggle(path)}
          className={`flex size-5 shrink-0 items-center justify-center rounded hover:text-fg ${leaf ? 'invisible' : ''}`}
        >
          <ChevronRight className={`size-3.5 transition-transform ${open ? 'rotate-90' : ''}`} aria-hidden />
        </button>
        <Link
          to="/files/$"
          params={{ _splat: toSplat(path) }}
          onClick={tree.onNavigate}
          aria-current={active ? 'page' : undefined}
          className="flex h-full min-w-0 flex-1 items-center gap-2"
          title={name}
        >
          {icon}
          <span className="truncate">{name}</span>
          {offline && <span className="ml-auto size-1.5 shrink-0 rounded-full bg-danger" aria-label="Unavailable" />}
        </Link>
      </div>
      {open && list.isPending && (
        <div className="flex h-8 items-center" style={{ paddingLeft: 4 + (depth + 1) * 14 + 26 }}>
          <Spinner className="size-3.5 text-muted" />
        </div>
      )}
      {open && list.isError && (
        <p className="py-1 text-xs text-danger" style={{ paddingLeft: 4 + (depth + 1) * 14 + 26 }}>
          Couldn’t load
        </p>
      )}
      {open && folders.length > 0 && (
        <ul>
          {folders.map((f) => (
            <TreeNode
              key={f.path}
              path={f.path}
              name={f.name}
              depth={depth + 1}
              tree={tree}
              icon={<EntryIcon entry={f} className="size-4" />}
            />
          ))}
        </ul>
      )}
    </li>
  )
}

function Favorites({ dir, onNavigate }: { dir: string; onNavigate?: () => void }) {
  const favs = useFavorites()
  const toggle = useToggleFavorite()
  return (
    <Section title="Favorites">
      {favs.data?.length === 0 && (
        <p className="px-2 text-xs leading-5 text-muted">Star a file or folder from its menu to keep it here.</p>
      )}
      <ul className="space-y-0.5">
        {favs.data?.map((f) => (
          <FavoriteItem key={f.path} f={f} dir={dir} onNavigate={onNavigate} onRemove={() => toggle.mutate({ path: f.path, on: false })} />
        ))}
      </ul>
    </Section>
  )
}

function FavoriteItem({ f, dir, onNavigate, onRemove }: {
  f: { path: string; name: string; isDir: boolean }
  dir: string
  onNavigate?: () => void
  onRemove: () => void
}) {
  const drop = useFolderDrop(f.path)
  const openDialog = useOpenDialog()
  const inner = (
    <>
      <EntryIcon entry={f} className="size-4" />
      <span className="truncate">{f.name}</span>
    </>
  )
  const linkCls = `${rowCls} pr-8 ${drop.over ? overCls : f.isDir && f.path === dir ? activeCls : ''}`
  return (
    <li className="group relative" title={f.path} {...(f.isDir ? drop.props : {})}>
      {f.isDir ? (
        <Link to="/files/$" params={{ _splat: toSplat(f.path) }} onClick={onNavigate} className={linkCls}>
          {inner}
        </Link>
      ) : (
        <button type="button" onClick={() => openDialog({ kind: 'preview', items: [f], index: 0 })} className={`${linkCls} w-full text-left`}>
          {inner}
        </button>
      )}
      <button
        type="button"
        aria-label={`Remove ${f.name} from favorites`}
        title="Remove from favorites"
        onClick={onRemove}
        className="absolute top-1.5 right-1.5 flex size-5 items-center justify-center rounded text-muted opacity-0 group-hover:opacity-100 hover:bg-hover hover:text-fg focus:opacity-100"
      >
        <X className="size-3.5" aria-hidden />
      </button>
    </li>
  )
}

/** The sidebar as a slide-in panel, for narrow screens. */
export function SidebarDrawer({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className={dialogOverlayCls} />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed inset-y-0 left-0 z-50 w-72 max-w-[85vw] border-r border-line bg-bg shadow-pop focus:outline-none"
        >
          <Dialog.Title className="sr-only">Navigation</Dialog.Title>
          <Sidebar onNavigate={() => onOpenChange(false)} />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
