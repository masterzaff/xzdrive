import { useMutation } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { api, unwrap } from '../api/client'
import { useInvalidateStatus } from '../lib/hooks'
import { Button, Card, ErrorText, Field } from '../lib/ui'

const MIN_LEN = 12

export function SetupPage({ onKit }: { onKit: (kit: string) => void }) {
  const [restore, setRestore] = useState(false)
  const [form, setForm] = useState({
    setupToken: '',
    password: '',
    passphrase: '',
    confirm: '',
    autoUnlock: true,
    recoveryKit: '',
  })
  const set = (k: keyof typeof form) => (e: { target: { value: string; checked?: boolean; type?: string } }) =>
    setForm((f) => ({ ...f, [k]: e.target.type === 'checkbox' ? e.target.checked : e.target.value }))

  const problem =
    form.password.length < MIN_LEN
      ? `Password needs at least ${MIN_LEN} characters.`
      : form.passphrase.length < MIN_LEN
        ? `Passphrase needs at least ${MIN_LEN} characters.`
        : form.password === form.passphrase
          ? 'Use a different password and passphrase.'
          : !restore && form.passphrase !== form.confirm
            ? "The passphrases don't match."
            : restore && !form.recoveryKit.trim()
              ? 'Paste your recovery kit.'
              : null

  const setup = useMutation({
    mutationFn: async () =>
      unwrap(
        await api.POST('/v1/setup', {
          body: {
            setupToken: form.setupToken.trim(),
            password: form.password,
            passphrase: form.passphrase,
            autoUnlock: form.autoUnlock,
            recoveryKit: restore ? form.recoveryKit.trim() : undefined,
          },
        }),
      ).recoveryKit,
    onSuccess: onKit,
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!problem) setup.mutate()
  }

  return (
    <Card title="Set up xzdrive">
      <form onSubmit={submit} className="space-y-4">
        <Field
          label="Setup token"
          hint="Printed in the server log on first start."
          value={form.setupToken}
          onChange={set('setupToken')}
          autoComplete="off"
          required
        />
        <Field
          label="Login password"
          hint="For signing in to this app."
          type="password"
          autoComplete="new-password"
          value={form.password}
          onChange={set('password')}
          required
        />
        <Field
          label="Encryption passphrase"
          hint="Protects your master key. Different from the login password; it can't be reset."
          type="password"
          autoComplete="off"
          value={form.passphrase}
          onChange={set('passphrase')}
          required
        />
        {!restore && (
          <Field
            label="Repeat passphrase"
            type="password"
            autoComplete="off"
            value={form.confirm}
            onChange={set('confirm')}
            required
          />
        )}
        <label className="flex items-start gap-2 text-sm">
          <input type="checkbox" checked={form.autoUnlock} onChange={set('autoUnlock')} className="mt-1" />
          <span>
            Unlock encryption automatically when the server starts
            <span className="block text-xs text-neutral-500">
              Keeps a key file on the server. Turn off to type the passphrase after every restart.
            </span>
          </span>
        </label>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={restore} onChange={(e) => setRestore(e.target.checked)} />
          Restore from an existing recovery kit
        </label>
        {restore && (
          <label className="block text-sm">
            <span className="mb-1 block font-medium">Recovery kit</span>
            <textarea
              value={form.recoveryKit}
              onChange={set('recoveryKit')}
              rows={3}
              spellCheck={false}
              className="w-full rounded-md border border-neutral-300 bg-white px-3 py-2 font-mono text-xs dark:border-neutral-700 dark:bg-neutral-900"
            />
            <span className="mt-1 block text-xs text-neutral-500">Use the passphrase that belongs to this kit.</span>
          </label>
        )}
        {problem && (form.password || form.passphrase) && <p className="text-sm text-neutral-500">{problem}</p>}
        <ErrorText error={setup.error} />
        <Button type="submit" disabled={!!problem || setup.isPending} className="w-full">
          {setup.isPending ? 'Setting up…' : 'Set up'}
        </Button>
      </form>
    </Card>
  )
}

/** Shown once after setup: the user must save the kit before continuing. */
export function RecoveryKitPage({ kit, onDone }: { kit: string; onDone: () => void }) {
  const [saved, setSaved] = useState(false)
  const [copied, setCopied] = useState(false)
  const [confirmed, setConfirmed] = useState(false)

  const download = () => {
    const text = [
      'xzdrive recovery kit',
      `Created: ${new Date().toISOString()}`,
      '',
      'With your encryption passphrase, this restores access to your encrypted',
      'files on a new server. Without both, encrypted files are lost for good.',
      'Keep it somewhere other than the xzdrive server.',
      '',
      kit,
      '',
    ].join('\n')
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'xzdrive-recovery-kit.txt'
    a.click()
    URL.revokeObjectURL(url)
    setSaved(true)
  }

  const copy = async () => {
    await navigator.clipboard.writeText(kit)
    setCopied(true)
    setSaved(true)
  }

  return (
    <Card title="Save your recovery kit">
      <div className="space-y-4 text-sm">
        <p>
          If this server is lost, the recovery kit plus your encryption passphrase is the only way back into your
          encrypted files. Store it outside the server, e.g. in a password manager or printed.
        </p>
        <pre className="overflow-x-auto rounded-md bg-neutral-100 p-3 font-mono text-xs break-all whitespace-pre-wrap dark:bg-neutral-900">
          {kit}
        </pre>
        <div className="flex gap-2">
          <Button type="button" onClick={download}>
            Download
          </Button>
          <Button type="button" variant="plain" onClick={copy}>
            {copied ? 'Copied' : 'Copy'}
          </Button>
        </div>
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            disabled={!saved}
            checked={confirmed}
            onChange={(e) => setConfirmed(e.target.checked)}
          />
          I saved the recovery kit somewhere safe
        </label>
        <Button type="button" disabled={!confirmed} onClick={onDone} className="w-full">
          Continue
        </Button>
      </div>
    </Card>
  )
}

export function LoginPage() {
  const [password, setPassword] = useState('')
  const invalidate = useInvalidateStatus()
  const login = useMutation({
    mutationFn: async () => unwrap(await api.POST('/v1/session', { body: { password } })),
    onSuccess: invalidate,
  })
  return (
    <Card title="Sign in to xzdrive">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          login.mutate()
        }}
        className="space-y-4"
      >
        <Field
          label="Password"
          type="password"
          autoComplete="current-password"
          autoFocus
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required
        />
        <ErrorText error={login.error} />
        <Button type="submit" disabled={!password || login.isPending} className="w-full">
          {login.isPending ? 'Signing in…' : 'Sign in'}
        </Button>
      </form>
    </Card>
  )
}

/** Shown above the app while encryption is locked; plain files still work. */
export function UnlockBanner() {
  const [passphrase, setPassphrase] = useState('')
  const invalidate = useInvalidateStatus()
  const unlock = useMutation({
    mutationFn: async () => unwrap(await api.POST('/v1/encryption/unlock', { body: { passphrase } })),
    onSuccess: () => {
      setPassphrase('')
      return invalidate()
    },
  })
  return (
    <div className="border-b border-amber-300 bg-amber-50 px-4 py-3 text-sm dark:border-amber-800 dark:bg-amber-950">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          unlock.mutate()
        }}
        className="mx-auto flex max-w-5xl flex-wrap items-center gap-2"
      >
        <span className="mr-auto">🔒 Encryption is locked. Encrypted files can't be opened or uploaded.</span>
        <input
          type="password"
          autoComplete="off"
          placeholder="Encryption passphrase"
          aria-label="Encryption passphrase"
          value={passphrase}
          onChange={(e) => setPassphrase(e.target.value)}
          className="rounded-md border border-amber-300 bg-white px-2 py-1 dark:border-amber-800 dark:bg-neutral-900"
        />
        <Button type="submit" disabled={!passphrase || unlock.isPending}>
          Unlock
        </Button>
        {unlock.error != null && (
          <span className="basis-full">
            <ErrorText error={unlock.error} />
          </span>
        )}
      </form>
    </div>
  )
}
