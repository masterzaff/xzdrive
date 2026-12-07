import { useNavigate, useLocation } from '@tanstack/react-router'
import { Check, ChevronsUpDown, Cloud, FileUp, FolderPlus, FolderUp, HardDrive, Layers, Pencil, Plus, Server, ShieldCheck, Unplug } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { useRef } from 'react'
import { useMountEncryptDefault } from '../lib/actions'
import { useOpenDialog } from '../lib/dialogs'
import { fromDirectoryInput } from '../lib/folderdrop'
import { asPicked, useUploadFiles } from '../lib/transfer'
import { currentDir, usageFraction, usageText, type DriveUsage } from '../lib/format'
import { useMounts } from '../lib/hooks'
import { menuContentCls, menuItemCls, menuLabelCls, menuSepCls } from '../lib/styles'

export function MountIcon({ type, className = 'size-4' }: { type: string; className?: string }) {
  if (type === 'drive') return <Cloud className={className} aria-hidden />
  if (type === 'webdav') return <Server className={className} aria-hidden />
  return <HardDrive className={className} aria-hidden />
}

/** Project-switcher style picker: which drive you're in, plus its settings. */
export function DriveSwitcher() {
  const navigate = useNavigate()
  const open = useOpenDialog()
  const mounts = useMounts()
  const setDefault = useMountEncryptDefault()
  const dir = currentDir(useLocation().pathname)
  const activeName = dir.split('/')[1] ?? ''
  const active = mounts.data?.find((m) => m.name === activeName)
  const go = (name: string) => navigate({ to: '/files/$', params: { _splat: name } })

  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <button className="flex h-8 min-w-0 items-center gap-2 rounded-md px-2 text-sm font-medium hover:bg-hover">
          {active ? <MountIcon type={active.type} className="size-4 text-muted" /> : <Layers className="size-4 text-muted" aria-hidden />}
          <span className="truncate">{active?.name ?? 'All drives'}</span>
          {active?.encryptDefault && <ShieldCheck className="size-3.5 shrink-0 text-enc" aria-label="Encrypts new uploads" />}
          {active && !active.available && <span className="size-1.5 shrink-0 rounded-full bg-danger" aria-label="Unavailable" />}
          <ChevronsUpDown className="size-3.5 shrink-0 text-muted" aria-hidden />
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className={`${menuContentCls} w-64`} align="start" sideOffset={6}>
          <DropdownMenu.Label className={menuLabelCls}>Drives</DropdownMenu.Label>
          <DropdownMenu.Item className={menuItemCls} onSelect={() => go('')}>
            <Layers className="size-4 text-muted" aria-hidden />
            <span className="flex-1">All drives</span>
            {!active && <Check className="size-4" aria-hidden />}
          </DropdownMenu.Item>
          {mounts.data?.map((m) => (
            <DropdownMenu.Item key={m.name} className={menuItemCls} onSelect={() => go(m.name)}>
              <MountIcon type={m.type} className="size-4 text-muted" />
              <span className="flex-1 truncate">{m.name}</span>
              {!m.available && <span className="text-xs text-danger">offline</span>}
              {m.available && m.usage?.free != null && <span className="shrink-0 text-xs text-muted">{formatFree(m.usage)}</span>}
              {m.name === activeName && <Check className="size-4" aria-hidden />}
            </DropdownMenu.Item>
          ))}
          <DropdownMenu.Item className={`${menuItemCls} text-muted`} onSelect={() => open({ kind: 'addDrive' })}>
            <Plus className="size-4" aria-hidden />
            Add a drive
          </DropdownMenu.Item>
          {active && (
            <>
              <DropdownMenu.Separator className={menuSepCls} />
              <DropdownMenu.Label className={menuLabelCls}>{active.name} settings</DropdownMenu.Label>
              <UsageBar usage={active.usage} />
              <DropdownMenu.CheckboxItem
                className={menuItemCls}
                checked={active.encryptDefault}
                onCheckedChange={(on) => setDefault.mutate({ name: active.name, encryptDefault: on })}
              >
                <ShieldCheck className="size-4 text-muted" aria-hidden />
                <span className="flex-1">Encrypt new uploads</span>
                <DropdownMenu.ItemIndicator>
                  <Check className="size-4" aria-hidden />
                </DropdownMenu.ItemIndicator>
              </DropdownMenu.CheckboxItem>
              <DropdownMenu.Item className={menuItemCls} onSelect={() => open({ kind: 'renameDrive', mount: active })}>
                <Pencil className="size-4 text-muted" aria-hidden />
                Rename drive
              </DropdownMenu.Item>
              <DropdownMenu.Item className={`${menuItemCls} text-danger`} onSelect={() => open({ kind: 'detach', mount: active })}>
                <Unplug className="size-4" aria-hidden />
                Detach drive
              </DropdownMenu.Item>
            </>
          )}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}

/** "12 GB" free, short, for the drive list. */
function formatFree(u: DriveUsage) {
  return (usageText({ free: u.free }) ?? '').replace(' free', '') + ' free'
}

/** The drive's space as a thin bar and a line of text; nothing when unknown. */
export function UsageBar({ usage }: { usage?: DriveUsage }) {
  const text = usageText(usage)
  if (!text) return null
  const f = usageFraction(usage)
  return (
    <div className="px-2 pb-2 pt-0.5">
      {f != null && (
        <div
          className="mb-1 h-1.5 overflow-hidden rounded-full bg-hover"
          role="meter"
          aria-label="Space used"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(f * 100)}
        >
          <div className={`h-full rounded-full ${f > 0.95 ? 'bg-danger' : 'bg-accent'}`} style={{ width: `${f * 100}%` }} />
        </div>
      )}
      <p className="text-xs text-muted">{text}</p>
    </div>
  )
}

export function NewMenu() {
  const open = useOpenDialog()
  const upload = useUploadFiles()
  const input = useRef<HTMLInputElement>(null)
  const folderInput = useRef<HTMLInputElement>(null)
  const dir = currentDir(useLocation().pathname)
  return (
    <>
    {/* Kept in the DOM: some browsers ignore click() on a detached file input. */}
    <input
      ref={input}
      type="file"
      multiple
      hidden
      data-testid="upload-input"
      onChange={(e) => {
        const files = Array.from(e.target.files ?? [])
        e.target.value = ''
        if (files.length) void upload(dir, asPicked(files))
      }}
    />
    <input
      ref={(el) => {
        folderInput.current = el
        el?.setAttribute('webkitdirectory', '') // not in React's types
      }}
      type="file"
      hidden
      onChange={(e) => {
        const picked = fromDirectoryInput(e.target.files ?? [])
        e.target.value = ''
        if (picked.length) void upload(dir, picked)
      }}
    />
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <button className="flex h-8 items-center gap-1.5 rounded-md bg-accent px-3 text-sm font-medium text-accent-fg hover:opacity-85">
          <Plus className="size-4" aria-hidden />
          New
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className={menuContentCls} align="end" sideOffset={6}>
          <DropdownMenu.Item className={menuItemCls} disabled={dir === '/'} onSelect={() => open({ kind: 'mkdir', dir })}>
            <FolderPlus className="size-4 text-muted" aria-hidden />
            New folder
          </DropdownMenu.Item>
          <DropdownMenu.Item className={menuItemCls} disabled={dir === '/'} onSelect={() => input.current?.click()}>
            <FileUp className="size-4 text-muted" aria-hidden />
            Upload files
          </DropdownMenu.Item>
          <DropdownMenu.Item className={menuItemCls} disabled={dir === '/'} onSelect={() => folderInput.current?.click()}>
            <FolderUp className="size-4 text-muted" aria-hidden />
            Upload folder
          </DropdownMenu.Item>
          <DropdownMenu.Separator className={menuSepCls} />
          <DropdownMenu.Item className={menuItemCls} onSelect={() => open({ kind: 'addDrive' })}>
            <HardDrive className="size-4 text-muted" aria-hidden />
            Add a drive
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
    </>
  )
}
