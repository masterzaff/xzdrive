import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import type { Entry, Mount } from '../api/client'
import { parentOf, useCreateMount, useDelete, useDeleteMount, useMkdir, useMove } from '../lib/actions'
import { DialogContext, type DialogRequest } from '../lib/dialogs'
import { googleRedirectUri, useConnectGoogle, useGoogleClient } from '../lib/google'
import { Field } from '../lib/ui'
import { enqueue } from '../lib/uploads'
import { ChoiceDialog, ConfirmDialog, FormDialog } from './overlays'

/** Owns the app's dialogs; children open them with useOpenDialog(). */
export function DialogHost({ children }: { children: ReactNode }) {
  const [req, setReq] = useState<DialogRequest | null>(null)
  const close = () => setReq(null)
  return (
    <DialogContext.Provider value={setReq}>
      {children}
      {req?.kind === 'mkdir' && <NewFolderDialog dir={req.dir} onClose={close} />}
      {req?.kind === 'rename' && <RenameDialog entry={req.entry} onClose={close} />}
      {req?.kind === 'delete' && <DeleteDialog entry={req.entry} onClose={close} />}
      {req?.kind === 'addDrive' && <AddDriveDialog onClose={close} />}
      {req?.kind === 'detach' && <DetachDialog mount={req.mount} onClose={close} />}
      {req?.kind === 'replace' && <ReplaceDialog {...req} onClose={close} />}
    </DialogContext.Provider>
  )
}

const join = (dir: string, name: string) => (dir === '/' ? '' : dir) + '/' + name

function nameProblem(name: string): string | null {
  if (!name.trim()) return 'Enter a name.'
  if (name.includes('/')) return 'Names can’t contain “/”.'
  if (name === '.' || name === '..') return 'That name is reserved.'
  return null
}

function NewFolderDialog({ dir, onClose }: { dir: string; onClose: () => void }) {
  const [name, setName] = useState('Untitled folder')
  const mkdir = useMkdir()
  const problem = nameProblem(name)
  return (
    <FormDialog
      open
      onOpenChange={onClose}
      title="New folder"
      submitLabel="Create"
      busy={mkdir.isPending}
      disabled={!!problem}
      onSubmit={() => mkdir.mutate(join(dir, name.trim()), { onSuccess: onClose })}
    >
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoFocus onFocus={(e) => e.target.select()} />
    </FormDialog>
  )
}

function RenameDialog({ entry, onClose }: { entry: Entry; onClose: () => void }) {
  const [name, setName] = useState(entry.name)
  const move = useMove()
  const problem = nameProblem(name) ?? (name.trim() === entry.name ? 'Same name.' : null)
  return (
    <FormDialog
      open
      onOpenChange={onClose}
      title="Rename"
      description={entry.encrypted ? 'The file stays encrypted.' : undefined}
      submitLabel="Rename"
      busy={move.isPending}
      disabled={!!problem}
      onSubmit={() => move.mutate({ from: entry.path, to: join(parentOf(entry.path), name.trim()) }, { onSuccess: onClose })}
    >
      <Field
        label="Name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        autoFocus
        onFocus={(e) => {
          // Select the name without the extension, like Drive does.
          const dot = entry.isDir ? -1 : e.target.value.lastIndexOf('.')
          e.target.setSelectionRange(0, dot > 0 ? dot : e.target.value.length)
        }}
      />
    </FormDialog>
  )
}

function DeleteDialog({ entry, onClose }: { entry: Entry; onClose: () => void }) {
  const del = useDelete()
  return (
    <ConfirmDialog
      open
      onOpenChange={onClose}
      title={`Delete “${entry.name}”?`}
      description={
        entry.isDir
          ? 'The folder and everything in it are deleted from the provider. There’s no trash yet, so this can’t be undone.'
          : 'The file is deleted from the provider. There’s no trash yet, so this can’t be undone.'
      }
      confirmLabel="Delete"
      busy={del.isPending}
      onConfirm={() => del.mutate(entry.path, { onSuccess: onClose })}
    />
  )
}

function DetachDialog({ mount, onClose }: { mount: Mount; onClose: () => void }) {
  const detach = useDeleteMount()
  return (
    <ConfirmDialog
      open
      onOpenChange={onClose}
      title={`Detach “${mount.name}”?`}
      description="xzdrive forgets this drive and its folder settings. Files on the provider are not touched; attach it again to get them back."
      confirmLabel="Detach"
      busy={detach.isPending}
      onConfirm={() => detach.mutate(mount.name, { onSuccess: onClose })}
    />
  )
}

function ReplaceDialog({ dir, files, conflicts, onClose }: { dir: string; files: File[]; conflicts: string[]; onClose: () => void }) {
  const clash = new Set(conflicts)
  const rest = files.filter((f) => !clash.has(f.name))
  const n = conflicts.length
  return (
    <ChoiceDialog
      open
      onOpenChange={onClose}
      title={n === 1 ? `Replace “${conflicts[0]}”?` : `Replace ${n} files?`}
      description={
        <>
          {n === 1 ? 'A file with this name already exists' : 'Files with these names already exist'} here. Replacing keeps the name and
          applies this folder’s encryption setting; the old content is gone.
          {n > 1 && <span className="mt-2 block truncate font-mono text-xs">{conflicts.slice(0, 5).join(', ')}{n > 5 ? ', …' : ''}</span>}
        </>
      }
      secondaryLabel={rest.length ? `Skip ${n === 1 ? 'it' : 'them'}` : 'Cancel'}
      onSecondary={() => {
        if (rest.length) enqueue(dir, rest)
        onClose()
      }}
      primaryLabel="Replace"
      onPrimary={() => {
        enqueue(dir, files)
        onClose()
      }}
    />
  )
}

type DriveType = 'local' | 'webdav' | 'drive'

function AddDriveDialog({ onClose }: { onClose: () => void }) {
  const [f, setF] = useState({
    name: '',
    type: 'webdav' as DriveType,
    root: '',
    url: '',
    user: '',
    pass: '',
    vendor: 'other',
    encryptDefault: false,
    clientId: '',
    clientSecret: '',
    editClient: false,
  })
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => setF((s) => ({ ...s, [k]: v }))
  const create = useCreateMount()
  const connect = useConnectGoogle()
  const google = useGoogleClient(f.type === 'drive')
  const needClient = f.type === 'drive' && (f.editClient || google.data?.configured === false)

  const problem = !/^[A-Za-z0-9._-]{1,64}$/.test(f.name)
    ? 'Name: letters, digits, “.”, “_” or “-”.'
    : f.type === 'webdav' && !/^https?:\/\//.test(f.url)
      ? 'Enter the WebDAV URL.'
      : f.type === 'local' && !f.root.startsWith('/')
        ? 'Enter an absolute folder path on the server.'
        : f.type === 'drive' && !google.data
          ? 'Checking Google setup…'
          : needClient && (!f.clientId.trim() || !f.clientSecret.trim())
            ? 'Enter the OAuth client ID and secret.'
            : null

  const submit = () => {
    if (f.type === 'drive') {
      connect.mutate({
        name: f.name,
        root: f.root,
        encryptDefault: f.encryptDefault,
        client: needClient ? { clientId: f.clientId, clientSecret: f.clientSecret } : undefined,
      })
      return
    }
    const options: Record<string, string> =
      f.type === 'webdav' ? { url: f.url, vendor: f.vendor, ...(f.user && { user: f.user }), ...(f.pass && { pass: f.pass }) } : {}
    create.mutate(
      { name: f.name, type: f.type, root: f.root, options, encryptDefault: f.encryptDefault },
      { onSuccess: onClose },
    )
  }

  const selectCls = 'w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm'
  return (
    <FormDialog
      open
      onOpenChange={onClose}
      title="Add a drive"
      description="Attach storage. Existing files stay as they are."
      submitLabel={f.type === 'drive' ? 'Continue to Google' : 'Add drive'}
      busy={create.isPending || connect.isPending}
      disabled={!!problem}
      onSubmit={submit}
    >
      <Field label="Name" hint="Shown as /name in xzdrive." value={f.name} onChange={(e) => set('name', e.target.value)} autoFocus />
      <label className="block text-sm">
        <span className="mb-1 block font-medium">Type</span>
        <select className={selectCls} value={f.type} onChange={(e) => set('type', e.target.value as DriveType)}>
          <option value="webdav">WebDAV</option>
          <option value="drive">Google Drive</option>
          <option value="local">Folder on the server</option>
        </select>
      </label>
      {f.type === 'webdav' && (
        <>
          <Field label="URL" placeholder="https://dav.example.com/remote.php/dav/files/me" value={f.url} onChange={(e) => set('url', e.target.value)} />
          <label className="block text-sm">
            <span className="mb-1 block font-medium">Server</span>
            <select className={selectCls} value={f.vendor} onChange={(e) => set('vendor', e.target.value)}>
              <option value="other">Other / generic</option>
              <option value="nextcloud">Nextcloud</option>
              <option value="owncloud">ownCloud</option>
              <option value="sharepoint">SharePoint</option>
              <option value="rclone">rclone serve webdav</option>
            </select>
          </label>
          <div className="grid grid-cols-2 gap-3">
            <Field label="User" autoComplete="off" value={f.user} onChange={(e) => set('user', e.target.value)} />
            <Field label="Password" type="password" autoComplete="new-password" value={f.pass} onChange={(e) => set('pass', e.target.value)} />
          </div>
          <Field label="Folder (optional)" hint="Only show this folder of the server." value={f.root} onChange={(e) => set('root', e.target.value)} />
        </>
      )}
      {f.type === 'drive' && (
        <>
          <Field
            label="Folder (optional)"
            placeholder="Backups/xzdrive"
            hint="A folder in My Drive. Empty shows all of My Drive."
            value={f.root}
            onChange={(e) => set('root', e.target.value)}
          />
          {needClient ? (
            <GoogleClientFields
              clientId={f.clientId}
              clientSecret={f.clientSecret}
              onChange={(k, v) => set(k, v)}
            />
          ) : (
            google.data && (
              <p className="text-xs text-muted">
                Using OAuth client <span className="font-mono">{google.data.clientId?.slice(0, 16)}…</span>{' '}
                <button type="button" className="underline hover:text-fg" onClick={() => set('editClient', true)}>
                  Change
                </button>
              </p>
            )
          )}
        </>
      )}
      {f.type === 'local' && (
        <Field label="Folder path" placeholder="/srv/storage" value={f.root} onChange={(e) => set('root', e.target.value)} />
      )}
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" checked={f.encryptDefault} onChange={(e) => set('encryptDefault', e.target.checked)} />
        <span>
          Encrypt new uploads by default
          <span className="block text-xs text-muted">Folders can override this. Existing files aren’t converted.</span>
        </span>
      </label>
      {problem && (f.name || f.url || f.root) && <p className="text-sm text-muted">{problem}</p>}
    </FormDialog>
  )
}

/** One-time setup: the owner's own Google Cloud OAuth client. */
function GoogleClientFields({
  clientId,
  clientSecret,
  onChange,
}: {
  clientId: string
  clientSecret: string
  onChange: (k: 'clientId' | 'clientSecret', v: string) => void
}) {
  const redirect = googleRedirectUri()
  return (
    <div className="space-y-3 rounded-lg border border-line p-3">
      <div className="text-sm font-medium">Google OAuth client (once per server)</div>
      <ol className="list-decimal space-y-1 pl-4 text-xs text-muted">
        <li>
          In Google Cloud Console, enable the Google Drive API and create an OAuth client of type{' '}
          <span className="text-fg">Web application</span>.
        </li>
        <li>
          Add this authorized redirect URI:
          <button
            type="button"
            className="mt-1 block w-full truncate rounded-md bg-hover px-2 py-1 text-left font-mono text-fg"
            title="Copy"
            onClick={() => void navigator.clipboard?.writeText(redirect).then(() => toast.success('Copied'))}
          >
            {redirect}
          </button>
        </li>
        <li>
          Set the consent screen’s publishing status to <span className="text-fg">In production</span>. In
          Testing, Google expires the sign-in after 7 days.
        </li>
      </ol>
      <Field label="Client ID" autoComplete="off" value={clientId} onChange={(e) => onChange('clientId', e.target.value)} />
      <Field
        label="Client secret"
        type="password"
        autoComplete="new-password"
        value={clientSecret}
        onChange={(e) => onChange('clientSecret', e.target.value)}
      />
    </div>
  )
}

