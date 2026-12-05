import { useMutation } from '@tanstack/react-query'
import { Outlet } from '@tanstack/react-router'
import { Lock, LockOpen, LogOut, UserRound } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { useState } from 'react'
import { Toaster } from 'sonner'
import { API_URL, api, errorMessage, unwrap } from './api/client'
import { DialogHost } from './components/Dialogs'
import { Sidebar } from './components/Sidebar'
import { useInvalidateStatus, useStatus } from './lib/hooks'
import { menuContentCls, menuItemCls } from './lib/styles'
import { Button, Spinner } from './lib/ui'
import { LoginPage, RecoveryKitPage, SetupPage, UnlockBanner } from './routes/auth'

/** Gates the app on setup, login and (softly) encryption unlock. */
export function Shell() {
  const [kit, setKit] = useState<string | null>(null)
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
  } else if (status.isError) {
    body = (
      <div className="space-y-3 p-6">
        <p className="text-danger">
          Can’t reach the xzdrive server at {API_URL}: {errorMessage(status.error)}
        </p>
        <Button variant="plain" onClick={() => status.refetch()}>
          Try again
        </Button>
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
          <TopBar locked={locked} />
          <div className="flex min-h-0 flex-1">
            <Sidebar />
            <main className="mr-0 mb-0 flex min-w-0 flex-1 flex-col overflow-hidden bg-surface md:mr-4 md:mb-4 md:rounded-2xl">
              {status.data.encryption === 'locked' && <UnlockBanner />}
              <Outlet />
            </main>
          </div>
        </div>
      </DialogHost>
    )
  }
  return (
    <div className="min-h-dvh bg-bg text-fg">
      {body}
      <Toaster theme="system" position="bottom-left" richColors closeButton />
    </div>
  )
}

function TopBar({ locked }: { locked: boolean }) {
  const invalidate = useInvalidateStatus()
  const lock = useMutation({
    mutationFn: async () => unwrap(await api.POST('/v1/encryption/lock')),
    onSuccess: invalidate,
  })
  const logout = useMutation({
    mutationFn: async () => unwrap(await api.DELETE('/v1/session')),
    onSuccess: invalidate,
  })
  return (
    <header className="flex h-16 shrink-0 items-center gap-3 px-4">
      <div className="flex w-60 items-center gap-2 pl-2 text-xl font-medium tracking-tight">
        <span className="flex size-8 items-center justify-center rounded-lg bg-accent text-sm font-bold text-accent-fg">
          xz
        </span>
        xzdrive
      </div>
      <div className="flex-1" />
      <span
        className={`hidden items-center gap-1.5 rounded-full px-3 py-1.5 text-xs font-medium sm:flex ${
          locked ? 'bg-warn-soft' : 'bg-enc-soft text-enc'
        }`}
        title={locked ? 'Encrypted files are unavailable until you unlock' : 'Encrypted files are available'}
      >
        {locked ? <Lock className="size-3.5" /> : <LockOpen className="size-3.5" />}
        {locked ? 'Locked' : 'Unlocked'}
      </span>
      <DropdownMenu.Root>
        <DropdownMenu.Trigger asChild>
          <button
            aria-label="Account"
            className="flex size-10 items-center justify-center rounded-full bg-accent-soft text-fg hover:opacity-80"
          >
            <UserRound className="size-5" />
          </button>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content className={menuContentCls} align="end" sideOffset={6}>
            <DropdownMenu.Item className={menuItemCls} disabled={locked} onSelect={() => lock.mutate()}>
              <Lock className="size-4 text-muted" aria-hidden />
              Lock encryption
            </DropdownMenu.Item>
            <DropdownMenu.Separator className="my-2 h-px bg-line" />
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
