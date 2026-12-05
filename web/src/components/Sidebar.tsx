import { Link, useLocation } from '@tanstack/react-router'
import { Cloud, EllipsisVertical, FolderPlus, HardDrive, Plus, Server, ShieldCheck, Unplug } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import type { Mount } from '../api/client'
import { useMountEncryptDefault } from '../lib/actions'
import { currentDir } from '../lib/format'
import { useOpenDialog } from '../lib/dialogs'
import { useMounts } from '../lib/hooks'
import { menuContentCls, menuItemCls } from '../lib/styles'
import { Spinner } from '../lib/ui'

export function MountIcon({ type, className = 'size-5' }: { type: string; className?: string }) {
  if (type === 'drive') return <Cloud className={className} aria-hidden />
  if (type === 'webdav') return <Server className={className} aria-hidden />
  return <HardDrive className={className} aria-hidden />
}

export function Sidebar() {
  const open = useOpenDialog()
  const dir = currentDir(useLocation().pathname)
  const mounts = useMounts()
  const activeMount = dir.split('/')[1] ?? ''

  return (
    <aside className="hidden w-64 shrink-0 flex-col gap-4 px-3 py-4 md:flex">
      <DropdownMenu.Root>
        <DropdownMenu.Trigger asChild>
          <button className="flex w-fit items-center gap-3 rounded-2xl bg-surface px-5 py-4 text-sm font-medium shadow-pop transition hover:bg-hover">
            <Plus className="size-5" aria-hidden />
            New
          </button>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content className={menuContentCls} align="start" sideOffset={6}>
            <DropdownMenu.Item
              className={menuItemCls}
              disabled={dir === '/'}
              onSelect={() => open({ kind: 'mkdir', dir })}
            >
              <FolderPlus className="size-4 text-muted" aria-hidden />
              New folder
            </DropdownMenu.Item>
            <DropdownMenu.Separator className="my-2 h-px bg-line" />
            <DropdownMenu.Item className={menuItemCls} onSelect={() => open({ kind: 'addDrive' })}>
              <HardDrive className="size-4 text-muted" aria-hidden />
              Add a drive
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>

      <nav aria-label="Drives" className="flex flex-col">
        <Link
          to="/files/$"
          params={{ _splat: '' }}
          className={`rounded-full px-4 py-2 text-sm font-medium ${dir === '/' ? 'bg-accent-soft' : 'hover:bg-hover'}`}
        >
          All drives
        </Link>
        {mounts.isPending && <Spinner className="m-4 size-4 text-muted" />}
        {mounts.data?.map((m) => (
          <DriveLink key={m.name} mount={m} active={m.name === activeMount} />
        ))}
        <button
          onClick={() => open({ kind: 'addDrive' })}
          className="mt-1 flex items-center gap-3 rounded-full px-4 py-2 text-left text-sm text-muted hover:bg-hover hover:text-fg"
        >
          <Plus className="size-5" aria-hidden />
          Add a drive
        </button>
      </nav>
    </aside>
  )
}

function DriveLink({ mount: m, active }: { mount: Mount; active: boolean }) {
  const open = useOpenDialog()
  const setDefault = useMountEncryptDefault()
  return (
    <div className={`group flex items-center rounded-full ${active ? 'bg-accent-soft' : 'hover:bg-hover'}`}>
      <Link
        to="/files/$"
        params={{ _splat: m.name }}
        className="flex min-w-0 flex-1 items-center gap-3 py-2 pl-4 text-sm"
        title={m.available ? m.name : `${m.name}: ${m.error ?? 'unavailable'}`}
      >
        <MountIcon type={m.type} />
        <span className="truncate">{m.name}</span>
        {m.encryptDefault && <ShieldCheck className="size-4 shrink-0 text-enc" aria-label="Encrypts new uploads" />}
        {!m.available && <span className="size-2 shrink-0 rounded-full bg-danger" aria-label="Unavailable" />}
      </Link>
      <DropdownMenu.Root>
        <DropdownMenu.Trigger asChild>
          <button
            aria-label={`${m.name} options`}
            className="mr-1 rounded-full p-1.5 text-muted opacity-0 group-hover:opacity-100 hover:bg-hover focus:opacity-100 data-[state=open]:opacity-100"
          >
            <EllipsisVertical className="size-4" />
          </button>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content className={menuContentCls} align="start" sideOffset={4}>
            <DropdownMenu.CheckboxItem
              className={menuItemCls}
              checked={m.encryptDefault}
              onCheckedChange={(on) => setDefault.mutate({ name: m.name, encryptDefault: on })}
            >
              <ShieldCheck className="size-4 text-muted" aria-hidden />
              <span className="flex-1">Encrypt new uploads</span>
              <DropdownMenu.ItemIndicator>✓</DropdownMenu.ItemIndicator>
            </DropdownMenu.CheckboxItem>
            <DropdownMenu.Separator className="my-2 h-px bg-line" />
            <DropdownMenu.Item className={`${menuItemCls} text-danger`} onSelect={() => open({ kind: 'detach', mount: m })}>
              <Unplug className="size-4" aria-hidden />
              Detach drive
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </div>
  )
}
