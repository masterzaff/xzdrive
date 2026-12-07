import { useMutation } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { toast } from 'sonner'
import { api, API_URL, unwrap } from '../api/client'
import { formatDate } from '../lib/format'
import { useInvalidateStatus } from '../lib/hooks'
import { saveKitFile } from '../lib/kit'
import { Button, Card, ErrorText, Field } from '../lib/ui'

const MIN_LEN = 12

export function SetupPage({ onKit }: { onKit: (kit: string) => void }) {
  const [fromBackup, setFromBackup] = useState(false)
  if (fromBackup) return <RestoreBackupPage onBack={() => setFromBackup(false)} />
  return <NewSetup onKit={onKit} onFromBackup={() => setFromBackup(true)} />
}

function NewSetup({ onKit, onFromBackup }: { onKit: (kit: string) => void; onFromBackup: () => void }) {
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
            <span className="block text-xs text-muted">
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
              className="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-xs"
            />
            <span className="mt-1 block text-xs text-muted">Use the passphrase that belongs to this kit.</span>
          </label>
        )}
        {problem && (form.password || form.passphrase) && <p className="text-sm text-muted">{problem}</p>}
        <ErrorText error={setup.error} />
        <Button type="submit" disabled={!!problem || setup.isPending} className="w-full">
          {setup.isPending ? 'Setting up…' : 'Set up'}
        </Button>
        <p className="text-center text-sm text-muted">
          Moving from another server?{' '}
          <button type="button" onClick={onFromBackup} className="font-medium text-fg underline-offset-2 hover:underline">
            Restore from a backup
          </button>
        </p>
      </form>
    </Card>
  )
}

/** Set up from an xzdrive backup file: drives, settings and login come back. */
function RestoreBackupPage({ onBack }: { onBack: () => void }) {
  const invalidate = useInvalidateStatus()
  const [file, setFile] = useState<File | null>(null)
  const [form, setForm] = useState({ setupToken: '', passphrase: '', recoveryKit: '', autoUnlock: true })
  const [changed, setChanged] = useState(false)

  const restore = useMutation({
    mutationFn: async () => {
      const fd = new FormData()
      fd.set('setupToken', form.setupToken.trim())
      fd.set('passphrase', form.passphrase)
      if (changed && form.recoveryKit.trim()) fd.set('recoveryKit', form.recoveryKit)
      fd.set('autoUnlock', String(form.autoUnlock))
      fd.set('file', file!)
      const res = await fetch(`${API_URL}/v1/setup/restore`, { method: 'POST', body: fd, credentials: 'include' })
      const body = await res.json().catch(() => null)
      if (!res.ok) throw body ?? new Error(`The server answered ${res.status}`)
      return body as { createdAt: string; mounts: number }
    },
    onSuccess: (r) => {
      toast.success(`Restored the backup from ${formatDate(r.createdAt)}`, {
        description: `${r.mounts} ${r.mounts === 1 ? 'drive' : 'drives'} reconnected. Search is rebuilding.`,
      })
      void invalidate()
    },
  })

  const problem = !file
    ? 'Choose a backup file.'
    : !form.passphrase
      ? 'Enter the encryption passphrase.'
      : changed && !form.recoveryKit.trim()
        ? 'Paste your current recovery kit.'
        : null

  return (
    <Card title="Restore from a backup">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (!problem) restore.mutate()
        }}
        className="space-y-4"
      >
        <p className="text-sm text-muted">
          Brings back your drives, folder settings, favorites, trash, app passwords and login password. Files stay where they are on
          the drives.
        </p>
        <Field
          label="Setup token"
          hint="Printed in the server log on first start."
          value={form.setupToken}
          onChange={(e) => setForm({ ...form, setupToken: e.target.value })}
          autoComplete="off"
          required
        />
        <label className="block text-sm">
          <span className="mb-1 block font-medium">Backup file</span>
          <input
            type="file"
            accept=".xzd"
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
            className="block w-full text-sm file:mr-3 file:h-9 file:rounded-md file:border file:border-line file:bg-surface file:px-3 file:text-sm file:font-medium hover:file:bg-hover"
          />
          <span className="mt-1 block text-xs text-muted">A file named like xzdrive-…backup.xzd.</span>
        </label>
        <Field
          label="Encryption passphrase"
          hint={changed ? 'The passphrase that goes with the recovery kit below.' : 'The one you had when the backup was made.'}
          type="password"
          autoComplete="off"
          value={form.passphrase}
          onChange={(e) => setForm({ ...form, passphrase: e.target.value })}
          required
        />
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={changed} onChange={(e) => setChanged(e.target.checked)} />
          I changed the passphrase after this backup was made
        </label>
        {changed && (
          <label className="block text-sm">
            <span className="mb-1 block font-medium">Current recovery kit</span>
            <textarea
              value={form.recoveryKit}
              onChange={(e) => setForm({ ...form, recoveryKit: e.target.value })}
              rows={3}
              spellCheck={false}
              className="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-xs"
            />
            <span className="mt-1 block text-xs text-muted">Paste the kit, or the whole saved kit file.</span>
          </label>
        )}
        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            checked={form.autoUnlock}
            onChange={(e) => setForm({ ...form, autoUnlock: e.target.checked })}
            className="mt-1"
          />
          <span>
            Unlock encryption automatically when the server starts
            <span className="block text-xs text-muted">Keeps a key file on the server.</span>
          </span>
        </label>
        {problem && (file || form.passphrase) && <p className="text-sm text-muted">{problem}</p>}
        <ErrorText error={restore.error} />
        <div className="flex gap-2">
          <Button type="button" variant="ghost" onClick={onBack}>
            Back
          </Button>
          <Button type="submit" disabled={!!problem || restore.isPending} className="flex-1">
            {restore.isPending ? 'Restoring…' : 'Restore'}
          </Button>
        </div>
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
    saveKitFile(kit)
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
        <pre data-native-menu className="overflow-x-auto rounded-md bg-sunken p-3 font-mono text-xs break-all whitespace-pre-wrap select-text">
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
    <div className="border-b border-warn-line bg-warn-soft px-4 py-2 text-sm">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          unlock.mutate()
        }}
        className="mx-auto flex max-w-6xl flex-wrap items-center gap-2"
      >
        <span className="mr-auto">Encryption is locked. Encrypted files can’t be opened or uploaded until you unlock.</span>
        <input
          type="password"
          autoComplete="off"
          placeholder="Encryption passphrase"
          aria-label="Encryption passphrase"
          value={passphrase}
          onChange={(e) => setPassphrase(e.target.value)}
          className="h-8 rounded-md border border-warn-line bg-surface px-2.5"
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
