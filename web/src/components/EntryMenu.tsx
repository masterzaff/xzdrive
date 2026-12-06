import { Check, ChevronRight, Copy, Download, ExternalLink, Eye, FolderInput, FolderOpen, Lock, LockOpen, Pencil, ShieldCheck, Star, StarOff, Trash } from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import type { ReactNode } from 'react'
import type { Entry } from '../api/client'
import { openFile, useSetPolicy } from '../lib/actions'
import { startConvert } from '../lib/jobs'
import { download } from '../lib/transfer'
import { useOpenDialog } from '../lib/dialogs'
import { useFavoritePaths, useToggleFavorite } from '../lib/shortcuts'
import { useMoveToTrash } from '../lib/trash'
import { menuContentCls, menuItemCls as itemCls, menuSepCls } from '../lib/styles'


// Radix ships the same part names for dropdown and context menus, so one
// item list renders inside either.
type Parts = typeof DropdownMenu
const partsFor = (kind: 'dropdown' | 'context') => (kind === 'context' ? (ContextMenu as unknown as Parts) : DropdownMenu)

function Item({ M, icon, children, onSelect, danger, disabled }: {
  M: Parts
  icon: ReactNode
  children: ReactNode
  onSelect: () => void
  danger?: boolean
  disabled?: boolean
}) {
  return (
    <M.Item className={`${itemCls} ${danger ? 'text-danger' : ''}`} onSelect={onSelect} disabled={disabled}>
      <span className="text-muted [&>svg]:size-4">{icon}</span>
      {children}
    </M.Item>
  )
}

/** Menu items for a file or folder; used by the row's ⋮ menu and right-click. */
export function EntryMenuItems({ entry, kind, onOpen, locked }: {
  entry: Entry
  kind: 'dropdown' | 'context'
  onOpen: () => void
  locked: boolean
}) {
  const M = partsFor(kind)
  const open = useOpenDialog()
  const trash = useMoveToTrash()
  const setPolicy = useSetPolicy()
  const isMountRoot = entry.path.split('/').length === 2
  const sep = <M.Separator className={menuSepCls} />
  const starred = useFavoritePaths().has(entry.path)
  const toggleFav = useToggleFavorite()
  const moveTo = (
    <Item M={M} icon={<FolderInput />} onSelect={() => open({ kind: 'moveTo', paths: [entry.path] })}>
      Move to…
    </Item>
  )
  const copyTo = (
    <Item M={M} icon={<Copy />} onSelect={() => open({ kind: 'moveTo', paths: [entry.path], copy: true })}>
      Copy to…
    </Item>
  )
  const star = (
    <Item M={M} icon={starred ? <StarOff /> : <Star />} onSelect={() => toggleFav.mutate({ path: entry.path, on: !starred })}>
      {starred ? 'Remove from favorites' : 'Add to favorites'}
    </Item>
  )

  if (entry.isDir) {
    const policy = entry.encryptPolicy ?? null
    const options: { value: boolean | null; label: string }[] = [
      { value: null, label: 'Inherit from parent' },
      { value: true, label: 'Encrypt' },
      { value: false, label: 'Don’t encrypt' },
    ]
    return (
      <>
        <Item M={M} icon={<FolderOpen />} onSelect={onOpen}>
          Open
        </Item>
        {!isMountRoot && (
          <>
            <Item M={M} icon={<Download />} onSelect={() => void download([entry])}>
              Download as zip
            </Item>
            {star}
            {moveTo}
            {copyTo}
            <Item M={M} icon={<Pencil />} onSelect={() => open({ kind: 'rename', entry })}>
              Rename
            </Item>
            {sep}
            <M.Sub>
              <M.SubTrigger className={itemCls}>
                <span className="text-muted [&>svg]:size-4">
                  <ShieldCheck />
                </span>
                <span className="flex-1">New uploads here</span>
                <ChevronRight className="size-4 text-muted" aria-hidden />
              </M.SubTrigger>
              <M.Portal>
                <M.SubContent className={menuContentCls} sideOffset={4}>
                  {options.map((o) => (
                    <M.Item
                      key={String(o.value)}
                      className={itemCls}
                      onSelect={() => setPolicy.mutate({ path: entry.path, encrypt: o.value })}
                    >
                      <span className="w-4">{policy === o.value && <Check className="size-4" />}</span>
                      {o.label}
                    </M.Item>
                  ))}
                </M.SubContent>
              </M.Portal>
            </M.Sub>
            <Item M={M} icon={<Lock />} disabled={locked} onSelect={() => open({ kind: 'convertMany', items: [entry] })}>
              Encrypt or decrypt contents…
            </Item>
            {sep}
            <Item M={M} icon={<Trash />} danger onSelect={() => trash.mutate(entry.path)}>
              Move to trash
            </Item>
          </>
        )}
      </>
    )
  }

  const needsKey = entry.encrypted && locked
  return (
    <>
      <Item M={M} icon={<Eye />} onSelect={onOpen} disabled={needsKey}>
        Open
      </Item>
      <Item M={M} icon={<ExternalLink />} onSelect={() => openFile(entry.path, false)} disabled={needsKey}>
        Open in new tab
      </Item>
      <Item M={M} icon={<Download />} onSelect={() => openFile(entry.path, true)} disabled={needsKey}>
        Download
      </Item>
      {star}
      {moveTo}
      {copyTo}
      {sep}
      <Item M={M} icon={<Pencil />} onSelect={() => open({ kind: 'rename', entry })}>
        Rename
      </Item>
      <Item
        M={M}
        icon={entry.encrypted ? <LockOpen /> : <Lock />}
        disabled={locked}
        onSelect={() => void startConvert({ paths: [entry.path], encrypt: !entry.encrypted })}
      >
        {entry.encrypted ? 'Decrypt (store as plain)' : 'Encrypt'}
      </Item>
      {sep}
      <Item M={M} icon={<Trash />} danger onSelect={() => trash.mutate(entry.path)}>
        Move to trash
      </Item>
    </>
  )
}
