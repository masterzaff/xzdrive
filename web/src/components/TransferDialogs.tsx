import { useQueryClient } from '@tanstack/react-query'
import { ChevronRight, Folder, FolderPlus, HardDrive } from 'lucide-react'
import { Dialog, RadioGroup } from 'radix-ui'
import { useState } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { baseName, parentOf, useMkdir } from '../lib/actions'
import type { Choice, DuplicateGroup } from '../lib/dialogs'
import { crumbs } from '../lib/format'
import { useList } from '../lib/hooks'
import { startConvert } from '../lib/jobs'
import { isWithin, joinPath, uniqueName } from '../lib/names'
import { dialogContentCls, dialogOverlayCls } from '../lib/styles'
import { useTransfer } from '../lib/transfer'
import { Button, Spinner } from '../lib/ui'

function Shell({ title, description, onClose, children, footer }: {
  title: string
  description?: React.ReactNode
  onClose: () => void
  children: React.ReactNode
  footer: React.ReactNode
}) {
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog.Portal>
        <Dialog.Overlay className={dialogOverlayCls} />
        <Dialog.Content className={dialogContentCls} {...(description ? {} : { 'aria-describedby': undefined })}>
          <Dialog.Title className="text-lg font-semibold tracking-tight">{title}</Dialog.Title>
          {description && <Dialog.Description className="mt-1 text-sm text-muted">{description}</Dialog.Description>}
          <div className="mt-4">{children}</div>
          <div className="mt-6 flex justify-end gap-2">{footer}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function Choices({ choices, value, onChange }: { choices: Choice[]; value: string; onChange: (v: string) => void }) {
  return (
    <RadioGroup.Root value={value} onValueChange={onChange} className="space-y-2" aria-label="What to do">
      {choices.map((c) => (
        <label
          key={c.value}
          className="flex cursor-pointer items-start gap-3 rounded-md border border-line p-3 text-sm has-[[data-state=checked]]:border-fg"
        >
          <RadioGroup.Item
            value={c.value}
            className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border border-line data-[state=checked]:border-fg"
          >
            <RadioGroup.Indicator className="size-2 rounded-full bg-fg" />
          </RadioGroup.Item>
          <span>
            <span className="font-medium">{c.label}</span>
            {c.hint && <span className="block text-muted">{c.hint}</span>}
          </span>
        </label>
      ))}
    </RadioGroup.Root>
  )
}

const nameList = (names: string[]) => (
  <span className="block truncate font-mono text-xs">
    {names.slice(0, 5).join(', ')}
    {names.length > 5 ? `, and ${names.length - 5} more` : ''}
  </span>
)

/** One choice for every name clash in a batch; the first choice is the default. */
export function ConflictDialog({ title, names, choices, confirmLabel, onChoose, onClose }: {
  title: string
  names: string[]
  choices: Choice[]
  confirmLabel: string
  onChoose: (value: string) => void
  onClose: () => void
}) {
  const [value, setValue] = useState(choices[0]?.value ?? '')
  return (
    <Shell
      title={title}
      description={names.length > 1 ? <>Applies to all of them: {nameList(names)}</> : undefined}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            autoFocus
            onClick={() => {
              onClose()
              onChoose(value)
            }}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <Choices choices={choices} value={value} onChange={setValue} />
    </Shell>
  )
}

/** Browse to a folder and move (or copy) the items there. */
export function MoveToDialog({ paths, copy, onClose }: { paths: string[]; copy?: boolean; onClose: () => void }) {
  const [dir, setDir] = useState(parentOf(paths[0] ?? '/'))
  const transfer = useTransfer()
  const verb = copy ? 'Copy' : 'Move'
  const moving = (p: string) => paths.some((m) => isWithin(p, m))
  // Copying into the same folder is fine (it makes "name (1)" copies).
  const here = dir === '/' || moving(dir) || (!copy && paths.every((p) => parentOf(p) === dir))
  return (
    <Shell
      title={paths.length === 1 ? `${verb} “${baseName(paths[0])}”` : `${verb} ${paths.length} items`}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            disabled={here}
            onClick={() => {
              onClose()
              void transfer(paths, dir, { copy })
            }}
          >
            {verb} here
          </Button>
        </>
      }
    >
      <FolderBrowser dir={dir} onDir={setDir} disabled={moving} />
    </Shell>
  )
}

/** Breadcrumbs and subfolders of dir, for picking a folder. */
function FolderBrowser({ dir, onDir, disabled }: { dir: string; onDir: (d: string) => void; disabled?: (p: string) => boolean }) {
  const list = useList(dir)
  const folders = (list.data ?? []).filter((e) => e.isDir).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
  const mkdir = useMkdir()
  const [naming, setNaming] = useState<{ dir: string; name: string } | null>(null)
  const name = naming?.dir === dir ? naming.name.trim() : ''
  const create = () => {
    if (!name || name.includes('/')) return
    const p = joinPath(dir, name)
    mkdir.mutate(p, {
      onSuccess: () => {
        setNaming(null)
        onDir(p)
      },
    })
  }
  return (
    <>
      <nav aria-label="Folder path" className="flex min-w-0 flex-wrap items-center gap-1 text-sm text-muted">
        <button className="hover:text-fg" onClick={() => onDir('/')}>
          All drives
        </button>
        {crumbs(dir).map((c) => (
          <span key={c.path} className="flex items-center gap-1">
            <ChevronRight className="size-3.5" aria-hidden />
            <button className={`hover:text-fg ${c.path === dir ? 'text-fg' : ''}`} onClick={() => onDir(c.path)}>
              {c.name}
            </button>
          </span>
        ))}
      </nav>
      <ul className="mt-3 h-64 overflow-y-auto rounded-md border border-line p-1 text-sm">
        {list.isPending && (
          <li className="flex justify-center p-6 text-muted">
            <Spinner />
          </li>
        )}
        {list.isError && <li className="p-3 text-danger">{errorMessage(list.error)}</li>}
        {list.data && folders.length === 0 && <li className="p-3 text-muted">No folders here.</li>}
        {folders.map((f) => (
          <li key={f.path}>
            <button
              disabled={disabled?.(f.path)}
              onClick={() => onDir(f.path)}
              className="flex h-9 w-full items-center gap-2 rounded px-2 text-left hover:bg-hover disabled:opacity-40"
            >
              {dir === '/' ? <HardDrive className="size-4 text-muted" aria-hidden /> : <Folder className="size-4 text-muted" aria-hidden />}
              <span className="truncate">{f.name}</span>
              <ChevronRight className="ml-auto size-4 text-muted" aria-hidden />
            </button>
          </li>
        ))}
      </ul>
      {dir !== '/' &&
        (naming?.dir === dir ? (
          <form
            className="mt-2 flex gap-2"
            onSubmit={(e) => {
              e.preventDefault()
              create()
            }}
          >
            <input
              autoFocus
              aria-label="New folder name"
              placeholder="Folder name"
              value={naming.name}
              onChange={(e) => setNaming({ dir, name: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === 'Escape') {
                  e.stopPropagation()
                  setNaming(null)
                }
              }}
              className="h-9 min-w-0 flex-1 rounded-md border border-line bg-surface px-3 text-sm outline-none focus:border-muted focus:ring-2 focus:ring-line"
            />
            <Button type="button" variant="ghost" onClick={() => setNaming(null)}>
              Cancel
            </Button>
            <Button type="submit" disabled={!name || name.includes('/') || mkdir.isPending}>
              {mkdir.isPending && <Spinner />}
              Create
            </Button>
          </form>
        ) : (
          <Button variant="ghost" className="mt-2 -ml-1 text-muted" onClick={() => setNaming({ dir, name: '' })}>
            <FolderPlus className="size-4" aria-hidden />
            New folder
          </Button>
        ))}
    </>
  )
}

/** Browse to a folder and choose it. */
export function PickFolderDialog({ title, action, onPick, onClose }: { title: string; action: string; onPick: (dir: string) => void; onClose: () => void }) {
  const [dir, setDir] = useState('/')
  return (
    <Shell
      title={title}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            disabled={dir === '/'}
            onClick={() => {
              onClose()
              onPick(dir)
            }}
          >
            {action}
          </Button>
        </>
      }
    >
      <FolderBrowser dir={dir} onDir={setDir} />
    </Shell>
  )
}

/** Resolve files/folders that share a name in one folder (Google Drive allows it). */
export function DuplicatesDialog({ dir, groups, onClose }: { dir: string; groups: DuplicateGroup[]; onClose: () => void }) {
  const qc = useQueryClient()
  const [value, setValue] = useState('rename')
  const [busy, setBusy] = useState(false)
  const files = groups.filter((g) => !g.isDir)
  const folders = groups.filter((g) => g.isDir)
  const run = async () => {
    setBusy(true)
    let fixed = 0
    for (const g of groups) {
      const mode = g.isDir ? 'merge' : (value as 'rename' | 'newest')
      try {
        unwrap(await api.POST('/v1/fs/dedupe', { body: { path: joinPath(dir, g.name), mode } }))
        fixed++
      } catch (err) {
        toast.error(`Couldn’t resolve “${g.name}”: ${errorMessage(err)}`)
      }
    }
    await Promise.all(['list', 'search', 'favorites', 'recent'].map((k) => qc.invalidateQueries({ queryKey: [k] })))
    setBusy(false)
    onClose()
    if (fixed) toast.success(`Resolved ${fixed} duplicate ${fixed === 1 ? 'name' : 'names'}`)
  }
  return (
    <Shell
      title="Names used more than once"
      description={
        <>
          The provider allows several items with one name in a folder, but a path can only point to one of them, so
          xzdrive can’t reliably open, move or encrypt them. {nameList(groups.map((g) => `${g.name}${g.isDir ? '/' : ''} ×${g.count}`))}
        </>
      }
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Not now
          </Button>
          <Button autoFocus disabled={busy} onClick={() => void run()}>
            {busy && <Spinner />}
            Resolve
          </Button>
        </>
      }
    >
      {files.length > 0 && (
        <Choices
          value={value}
          onChange={setValue}
          choices={[
            { value: 'rename', label: 'Keep all', hint: `Rename the older copies, e.g. “${uniqueName(files[0].name, new Set([files[0].name]))}”` },
            { value: 'newest', label: 'Keep the newest only', hint: 'Older copies go to the provider’s trash' },
          ]}
        />
      )}
      {folders.length > 0 && (
        <p className="mt-3 text-sm text-muted">
          Same-named folders ({folders.map((f) => f.name).join(', ')}) are merged into one; files inside that then share a
          name show up here when you open that folder.
        </p>
      )}
    </Shell>
  )
}

/** Encrypt or decrypt files and whole folders in place, as a background job. */
export function ConvertManyDialog({ items, onClose }: { items: Entry[]; onClose: () => void }) {
  const files = items.filter((e) => !e.isDir)
  const folders = items.filter((e) => e.isDir)
  const allEncrypted = !folders.length && files.length > 0 && files.every((f) => f.encrypted)
  const [value, setValue] = useState(allEncrypted ? 'decrypt' : 'encrypt')
  const [policy, setPolicy] = useState(true)
  const encrypt = value === 'encrypt'
  const what = items.length === 1 ? `“${items[0].name}”` : `${items.length} items`
  return (
    <Shell
      title={`Encrypt or decrypt ${what}`}
      description={
        <>
          {folders.length > 0 ? 'Every file inside the folders is included. ' : ''}Files are rewritten in place one by one
          in the background, and files already done are skipped.
        </>
      }
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            autoFocus
            onClick={() => {
              onClose()
              void startConvert({ paths: items.map((e) => e.path), encrypt, ...(folders.length && policy ? { setPolicy: true } : {}) })
            }}
          >
            {encrypt ? 'Encrypt' : 'Decrypt'}
          </Button>
        </>
      }
    >
      <Choices
        value={value}
        onChange={setValue}
        choices={[
          { value: 'encrypt', label: 'Encrypt', hint: 'Only xzdrive (with your passphrase) can read them on the provider' },
          { value: 'decrypt', label: 'Decrypt', hint: 'Store as plain files the provider and other apps can read' },
        ]}
      />
      {folders.length > 0 && (
        <label className="mt-4 flex cursor-pointer items-start gap-3 text-sm">
          <input type="checkbox" checked={policy} onChange={(e) => setPolicy(e.target.checked)} className="mt-0.5 size-4 accent-fg" />
          <span>
            Also {encrypt ? 'encrypt' : 'don’t encrypt'} new uploads in {folders.length === 1 ? 'this folder' : 'these folders'}
          </span>
        </label>
      )}
    </Shell>
  )
}
