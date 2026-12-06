import { Copy, CopyPlus, Download, FolderInput, Scissors, ShieldCheck, Star, Trash } from 'lucide-react'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import type { ReactNode } from 'react'
import type { Entry } from '../api/client'
import { useBulkActions } from '../lib/bulk'
import { menuItemCls, menuSepCls } from '../lib/styles'

type Parts = typeof DropdownMenu
const partsFor = (kind: 'dropdown' | 'context') => (kind === 'context' ? (ContextMenu as unknown as Parts) : DropdownMenu)

/** Menu items for a multi-selection (right-click or ⋮ on a selected item). */
export function BulkMenuItems({ items, kind }: { items: Entry[]; kind: 'dropdown' | 'context' }) {
  const M = partsFor(kind)
  const a = useBulkActions(items)
  const item = (icon: ReactNode, label: string, onSelect: () => void, opts: { danger?: boolean; disabled?: boolean } = {}) => (
    <M.Item className={`${menuItemCls} ${opts.danger ? 'text-danger' : ''}`} onSelect={onSelect} disabled={opts.disabled}>
      <span className="text-muted [&>svg]:size-4">{icon}</span>
      {label}
    </M.Item>
  )
  return (
    <>
      <M.Label className="px-2.5 pt-2 pb-1 text-xs text-muted">{a.count} selected</M.Label>
      {item(<Download />, a.fileCount ? `Download ${a.fileCount} ${a.fileCount === 1 ? 'file' : 'files'}` : 'Download', a.download, {
        disabled: !a.fileCount,
      })}
      {item(<FolderInput />, 'Move to…', a.moveTo)}
      {item(<CopyPlus />, 'Copy to…', a.copyTo)}
      {item(<Scissors />, 'Cut', a.cut)}
      {item(<Copy />, 'Copy', a.copy)}
      {item(<ShieldCheck />, 'Encrypt or decrypt…', a.convert, { disabled: a.locked })}
      {item(<Star />, a.allStarred ? 'Remove from favorites' : 'Add to favorites', () => void a.star())}
      <M.Separator className={menuSepCls} />
      {item(<Trash />, 'Move to trash', a.trash, { danger: true })}
    </>
  )
}
