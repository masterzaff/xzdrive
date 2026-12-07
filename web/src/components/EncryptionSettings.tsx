import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Lock, LockOpen } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap } from '../api/client'
import { useInvalidateStatus } from '../lib/hooks'
import { saveKitFile } from '../lib/kit'
import { dialogContentCls, dialogOverlayCls } from '../lib/styles'
import { Button, Field, Spinner } from '../lib/ui'
import { FormDialog } from './overlays'

const MIN_LEN = 12

/** Settings → Encryption: auto-unlock, passphrase, recovery kit, key folder. */
export function EncryptionSettings() {
  const qc = useQueryClient()
  const invalidateStatus = useInvalidateStatus()
  const enc = useQuery({ queryKey: ['encryption'], queryFn: async () => unwrap(await api.GET('/v1/encryption')) })
  const [kit, setKit] = useState<{ kit: string; changed: boolean } | null>(null)
  const [changing, setChanging] = useState(false)

  const auto = useMutation({
    mutationFn: async (enabled: boolean) => unwrap(await api.PUT('/v1/encryption/auto-unlock', { body: { enabled } })),
    onSuccess: (_, enabled) => {
      void qc.invalidateQueries({ queryKey: ['encryption'] })
      void invalidateStatus()
      toast.success(enabled ? 'Encryption unlocks by itself when the server starts' : 'Key file removed: unlock after each restart')
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
  const showKit = useMutation({
    mutationFn: async () => unwrap(await api.GET('/v1/encryption/recovery-kit')).recoveryKit,
    onSuccess: (k) => setKit({ kit: k, changed: false }),
    onError: (err) => toast.error(errorMessage(err)),
  })

  const d = enc.data
  const locked = d?.state !== 'unlocked'
  return (
    <section className="space-y-4">
      <div>
        <h2 className="text-lg font-semibold">Encryption</h2>
        <p className="mt-1 text-sm text-muted">
          A random master key encrypts your files. Your passphrase locks the master key; the recovery kit is that locked key, for
          getting back in on a new server.
        </p>
      </div>
      {enc.isPending && <Spinner className="size-5 text-muted" />}
      {enc.isError && <p className="text-sm text-danger">{errorMessage(enc.error)}</p>}
      {d && (
        <>
          <div className="flex items-center gap-2 text-sm">
            {locked ? <Lock className="size-4 text-muted" aria-hidden /> : <LockOpen className="size-4 text-enc" aria-hidden />}
            {locked ? 'Locked: unlock to change these.' : 'Unlocked until the server restarts or you lock it.'}
          </div>

          <label className={`flex items-start gap-3 text-sm ${locked ? 'opacity-60' : ''}`}>
            <input
              type="checkbox"
              className="mt-0.5 size-4 accent-fg"
              checked={d.autoUnlock}
              disabled={locked || auto.isPending}
              onChange={(e) => auto.mutate(e.target.checked)}
            />
            <span>
              <span className="font-medium">Unlock automatically when the server starts</span>
              <span className="mt-0.5 block text-muted">
                Keeps a key file in the key folder. Convenient, but anyone who copies the server’s key folder and database can
                open your encrypted files. Off: type the passphrase once after each restart; opening the app doesn’t ask.
              </span>
            </span>
          </label>

          <div className="flex flex-wrap gap-2">
            <Button variant="plain" disabled={locked} onClick={() => setChanging(true)}>
              <KeyRound className="size-4" aria-hidden />
              Change passphrase…
            </Button>
            <Button variant="plain" disabled={locked || showKit.isPending} onClick={() => showKit.mutate()}>
              {showKit.isPending && <Spinner />}
              Show recovery kit
            </Button>
          </div>

          <div className="rounded-lg border border-line px-4 py-3 text-sm">
            <div className="font-medium">Key folder</div>
            <div className="mt-1 font-mono text-xs break-all text-muted select-text" data-native-menu>
              {d.keyDir}
            </div>
            <p className="mt-2 text-muted">
              Holds <code className="font-mono text-xs">server.key</code> (it unlocks drive sign-ins) and, with automatic unlock,{' '}
              <code className="font-mono text-xs">kek.key</code>. To keep them elsewhere, e.g.{' '}
              <code className="font-mono text-xs">~/secrets/xzdrive</code>, stop the server, move the files there, and start it with{' '}
              <code className="font-mono text-xs">XZD_KEY_DIR</code> set to that folder.
            </p>
          </div>
        </>
      )}

      {changing && (
        <ChangePassphraseDialog
          onClose={() => setChanging(false)}
          onChanged={(k) => {
            setChanging(false)
            setKit({ kit: k, changed: true })
          }}
        />
      )}
      {kit && <KitDialog kit={kit.kit} changed={kit.changed} onClose={() => setKit(null)} />}
    </section>
  )
}

function ChangePassphraseDialog({ onClose, onChanged }: { onClose: () => void; onChanged: (kit: string) => void }) {
  const [f, setF] = useState({ old: '', next: '', repeat: '' })
  const change = useMutation({
    mutationFn: async () =>
      unwrap(await api.PUT('/v1/encryption/passphrase', { body: { oldPassphrase: f.old, newPassphrase: f.next } })).recoveryKit,
    onSuccess: onChanged,
  })
  const problem =
    f.next.length < MIN_LEN
      ? `The new passphrase needs at least ${MIN_LEN} characters.`
      : f.next !== f.repeat
        ? 'The new passphrases don’t match.'
        : f.next === f.old
          ? 'That’s the current passphrase.'
          : null
  return (
    <FormDialog
      open
      onOpenChange={(o) => !o && onClose()}
      title="Change the encryption passphrase"
      description="Your files aren’t touched: only the lock on the master key changes. You’ll get a new recovery kit."
      submitLabel="Change passphrase"
      busy={change.isPending}
      disabled={!f.old || !!problem}
      onSubmit={() => change.mutate()}
    >
      <Field label="Current passphrase" type="password" autoComplete="off" value={f.old} onChange={(e) => setF({ ...f, old: e.target.value })} />
      <Field label="New passphrase" type="password" autoComplete="off" value={f.next} onChange={(e) => setF({ ...f, next: e.target.value })} />
      <Field label="Repeat new passphrase" type="password" autoComplete="off" value={f.repeat} onChange={(e) => setF({ ...f, repeat: e.target.value })} />
      {f.next && problem && <p className="text-sm text-muted">{problem}</p>}
      {change.isError && <p className="text-sm text-danger">{errorMessage(change.error)}</p>}
    </FormDialog>
  )
}

function KitDialog({ kit, changed, onClose }: { kit: string; changed: boolean; onClose: () => void }) {
  const [copied, setCopied] = useState(false)
  let note: ReactNode = 'With your passphrase, this gets you back into your encrypted files on a new server. Keep it outside the server.'
  if (changed)
    note = (
      <>
        Passphrase changed. Save this new kit and throw away the old one: the old kit, and backups made before now, still open with
        the old passphrase.
      </>
    )
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog.Portal>
        <Dialog.Overlay className={dialogOverlayCls} />
        <Dialog.Content className={dialogContentCls}>
          <Dialog.Title className="text-lg font-semibold tracking-tight">{changed ? 'Your new recovery kit' : 'Recovery kit'}</Dialog.Title>
          <Dialog.Description className="mt-1 text-sm text-muted">{note}</Dialog.Description>
          <pre
            data-native-menu
            className="mt-4 overflow-x-auto rounded-md bg-sunken p-3 font-mono text-xs break-all whitespace-pre-wrap select-text"
          >
            {kit}
          </pre>
          <div className="mt-4 flex flex-wrap justify-end gap-2">
            <Button
              variant="plain"
              onClick={() => {
                void navigator.clipboard.writeText(kit)
                setCopied(true)
              }}
            >
              {copied ? 'Copied' : 'Copy'}
            </Button>
            <Button variant="plain" onClick={() => saveKitFile(kit)}>
              Download
            </Button>
            <Button onClick={onClose}>Done</Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
