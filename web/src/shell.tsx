import { useMutation } from '@tanstack/react-query'
import { Link, Outlet } from '@tanstack/react-router'
import { HardDriveDownload, Lock, LockOpen, LogOut, Menu, Search, Settings } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { useState } from 'react'
import { Toaster } from 'sonner'
import { api, errorMessage, isNetworkError, unwrap } from './api/client'
import { DialogHost } from './components/Dialogs'
import { OfflineBanner, OfflinePage } from './components/Offline'
import { useOpenDialog } from './lib/dialogs'
import { DriveSwitcher, NewMenu } from './components/Nav'
import { SearchBox } from './components/SearchBox'
import { Sidebar, SidebarDrawer } from './components/Sidebar'
import { ActivityPanel } from './components/ActivityPanel'
import { useInvalidateStatus, useStatus } from './lib/hooks'
import { menuContentCls, menuItemCls, menuSepCls } from './lib/styles'
import { Button, Spinner } from './lib/ui'
import { LoginPage, RecoveryKitPage, SetupPage, UnlockBanner } from './routes/auth'

/** Gates the app on setup, login and (softly) encryption unlock. */
export function Shell() {
  const [kit, setKit] = useState<string | null>(null)
  const [drawer, setDrawer] = useState(false)
  const invalidate = useInvalidateStatus()
  const status = useStatus()

  let body
  if (kit) {
    body = <RecoveryKitPage kit={kit} onDone={() => invalidate().then(() => setKit(null))} />
  } else if (status.isPending) {
    body = (
      <div className="flex min-h-dvh items-center justify-center text-muted">
        <Spinner className="size-6" />
      </div>
    )
  } else if (!status.data && isNetworkError(status.error)) {
    body = <OfflinePage checking={status.isFetching} onRetry={() => void status.refetch()} />
  } else if (!status.data) {
    body = (
      <div className="flex min-h-dvh items-center justify-center p-4">
        <div className="max-w-sm space-y-4 text-center">
          <p className="text-danger">The server answered with an error: {errorMessage(status.error)}</p>
          <Button variant="plain" onClick={() => status.refetch()}>
            Try again
          </Button>
        </div>
      </div>
    )
  } else if (!status.data.setUp) {
    body = <SetupPage onKit={setKit} />
  } else if (!status.data.authenticated) {
    body = <LoginPage />
  } else {
    const locked = status.data.encryption !== 'unlocked'
    body = (
      <DialogHost>
        <div className="flex h-dvh flex-col">
          <TopBar locked={locked} onMenu={() => setDrawer(true)} />
          {status.isError && isNetworkError(status.error) && <OfflineBanner checking={status.isFetching} onRetry={() => void status.refetch()} />}
          {status.data.encryption === 'locked' && <UnlockBanner />}
          <div className="flex min-h-0 flex-1">
            <aside className="hidden w-60 shrink-0 border-r border-line md:block">
              <Sidebar />
            </aside>
            <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
              <Outlet />
            </main>
          </div>
        </div>
        <SidebarDrawer open={drawer} onOpenChange={setDrawer} />
        <ActivityPanel />
      </DialogHost>
    )
  }
  return (
    <div className="min-h-dvh bg-bg text-fg">
      {body}
      <Toaster theme="system" position="bottom-right" />
    </div>
  )
}

function TopBar({ locked, onMenu }: { locked: boolean; onMenu: () => void }) {
  const invalidate = useInvalidateStatus()
  const openDialog = useOpenDialog()
  const lock = useMutation({
    mutationFn: async () => unwrap(await api.POST('/v1/encryption/lock')),
    onSuccess: invalidate,
  })
  const logout = useMutation({
    mutationFn: async () => unwrap(await api.DELETE('/v1/session')),
    onSuccess: invalidate,
  })
  return (
    <header className="flex h-14 shrink-0 items-center gap-1 border-b border-line px-3 sm:px-4">
      <button
        aria-label="Open navigation"
        onClick={onMenu}
        className="mr-1 inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg md:hidden"
      >
        <Menu className="size-4" />
      </button>
      <div className="flex shrink-0 items-center gap-2 pr-1 font-semibold tracking-tight">
        <span className="flex size-6 items-center justify-center rounded-md bg-accent font-mono text-[11px] font-bold text-accent-fg">
          xz
        </span>
        <span>drive</span>
      </div>
      <svg viewBox="0 0 24 24" className="size-5 shrink-0 text-line" aria-hidden>
        <path d="M16.88 3.549L7.12 20.451" stroke="currentColor" strokeWidth="1.5" />
      </svg>
      <DriveSwitcher />
      <div className="flex flex-1 justify-center px-2">
        <div className="hidden w-full max-w-sm sm:block">
          <SearchBox />
        </div>
      </div>
      <Link
        to="/search"
        search={{ q: '' }}
        aria-label="Search"
        className="inline-flex size-8 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg sm:hidden"
      >
        <Search className="size-4" />
      </Link>
      <span
        className={`mr-2 hidden items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium sm:flex ${
          locked ? 'border-warn-line bg-warn-soft' : 'border-transparent bg-enc-soft text-enc'
        }`}
        title={locked ? 'Encrypted files are unavailable until you unlock' : 'Encrypted files are available'}
      >
        {locked ? <Lock className="size-3" /> : <LockOpen className="size-3" />}
        {locked ? 'Locked' : 'Unlocked'}
      </span>
      <NewMenu />
      <DropdownMenu.Root>
        <DropdownMenu.Trigger asChild>
          <button
            aria-label="Account"
            className="ml-2 size-8 rounded-full bg-gradient-to-br from-neutral-400 via-neutral-600 to-neutral-900 ring-1 ring-line hover:opacity-85 dark:from-neutral-200 dark:via-neutral-500 dark:to-neutral-800"
          />
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content className={menuContentCls} align="end" sideOffset={6}>
            <DropdownMenu.Item className={menuItemCls} asChild>
              <Link to="/settings">
                <Settings className="size-4 text-muted" aria-hidden />
                Settings
              </Link>
            </DropdownMenu.Item>
            <DropdownMenu.Item className={menuItemCls} onSelect={() => openDialog({ kind: 'webdav' })}>
              <HardDriveDownload className="size-4 text-muted" aria-hidden />
              WebDAV access
            </DropdownMenu.Item>
            <DropdownMenu.Item className={menuItemCls} disabled={locked} onSelect={() => lock.mutate()}>
              <Lock className="size-4 text-muted" aria-hidden />
              Lock encryption
            </DropdownMenu.Item>
            <DropdownMenu.Separator className={menuSepCls} />
            <DropdownMenu.Item className={menuItemCls} onSelect={() => logout.mutate()}>
              <LogOut className="size-4 text-muted" aria-hidden />
              Sign out
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </header>
  )
}
