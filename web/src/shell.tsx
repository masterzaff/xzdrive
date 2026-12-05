import { useMutation, useQuery } from '@tanstack/react-query'
import { Outlet } from '@tanstack/react-router'
import { useState } from 'react'
import { API_URL, api, errorMessage, unwrap } from './api/client'
import { useInvalidateStatus } from './lib/hooks'
import { Button } from './lib/ui'
import { LoginPage, RecoveryKitPage, SetupPage, UnlockBanner } from './routes/auth'

/** Gates the app on setup, login and (softly) encryption unlock. */
export function Shell() {
  const [kit, setKit] = useState<string | null>(null)
  const invalidate = useInvalidateStatus()
  const status = useQuery({
    queryKey: ['status'],
    queryFn: async () => unwrap(await api.GET('/v1/status')),
  })

  let body
  if (kit) {
    body = <RecoveryKitPage kit={kit} onDone={() => invalidate().then(() => setKit(null))} />
  } else if (status.isPending) {
    body = <p className="p-4 text-neutral-500">Loading…</p>
  } else if (status.isError) {
    body = (
      <div className="space-y-2 p-4">
        <p className="text-red-600">
          Can't reach the xzdrive server at {API_URL}: {errorMessage(status.error)}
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
    body = (
      <>
        <Header locked={status.data.encryption !== 'unlocked'} />
        {status.data.encryption === 'locked' && <UnlockBanner />}
        <Outlet />
      </>
    )
  }
  return (
    <div className="min-h-dvh bg-white text-neutral-900 dark:bg-neutral-950 dark:text-neutral-100">{body}</div>
  )
}

function Header({ locked }: { locked: boolean }) {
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
    <header className="flex items-center gap-2 border-b border-neutral-200 px-4 py-2 dark:border-neutral-800">
      <span className="mr-auto font-semibold">xzdrive</span>
      {!locked && (
        <Button variant="plain" onClick={() => lock.mutate()} disabled={lock.isPending} title="Forget the master key until you unlock again">
          Lock
        </Button>
      )}
      <Button variant="plain" onClick={() => logout.mutate()} disabled={logout.isPending}>
        Sign out
      </Button>
    </header>
  )
}
