import { useLocation, useNavigate } from '@tanstack/react-router'
import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import type { Entry, Mount } from '../api/client'
import { parentOf, useCreateMount, useDeleteMount, useMkdir, useMove, useRenameMount } from '../lib/actions'
import { DialogContext, type DialogRequest } from '../lib/dialogs'
import { currentDir } from '../lib/format'
import { googleRedirectUri, useConnectGoogle, useGoogleClient } from '../lib/google'
import { Field } from '../lib/ui'
import { ConfirmDialog, FormDialog } from './overlays'
import { PreviewDialog } from './Preview'
import { ConflictDialog, ConvertManyDialog, DuplicatesDialog, MoveToDialog } from './TransferDialogs'
import { WebDavDialog } from './WebDavDialog'

/** Owns the app's dialogs; children open them with useOpenDialog(). */
export function DialogHost({ children }: { children: ReactNode }) {
  const [req, setReq] = useState<DialogRequest | null>(null)
  const close = () => setReq(null)
  return (
    <DialogContext.Provider value={setReq}>
      {children}
      {req?.kind === 'mkdir' && <NewFolderDialog dir={req.dir} onClose={close} />}
      {req?.kind === 'rename' && <RenameDialog entry={req.entry} onClose={close} />}
      {req?.kind === 'addDrive' && <AddDriveDialog onClose={close} />}
      {req?.kind === 'webdav' && <WebDavDialog onClose={close} />}
      {req?.kind === 'detach' && <DetachDialog mount={req.mount} onClose={close} />}
      {req?.kind === 'renameDrive' && <RenameDriveDialog mount={req.mount} onClose={close} />}
      {req?.kind === 'conflict' && <ConflictDialog {...req} onClose={close} />}
      {req?.kind === 'moveTo' && <MoveToDialog paths={req.paths} copy={req.copy} onClose={close} />}
      {req?.kind === 'convertMany' && <ConvertManyDialog items={req.items} onClose={close} />}
      {req?.kind === 'preview' && <PreviewDialog items={req.items} index={req.index} onClose={close} />}
      {req?.kind === 'duplicates' && <DuplicatesDialog dir={req.dir} groups={req.groups} onClose={close} />}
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

function RenameDriveDialog({ mount, onClose }: { mount: Mount; onClose: () => void }) {
  const [name, setName] = useState(mount.name)
  const rename = useRenameMount()
  const navigate = useNavigate()
  const dir = currentDir(useLocation().pathname)
  const to = name.trim()
  const problem = !/^[A-Za-z0-9._-]{1,64}$/.test(to)
    ? "Use letters, digits, '.', '_' or '-' (up to 64)."
    : to === mount.name
      ? 'Same name.'
      : null
  return (
    <FormDialog
      open
      onOpenChange={onClose}
      title={`Rename “${mount.name}”`}
      description={`Paths on this drive start with /${to || mount.name}. Favorites, folder settings, trash and backups follow; old links and WebDAV paths stop working. Files on the provider aren't touched.`}
      submitLabel="Rename"
      busy={rename.isPending}
      disabled={!!problem}
      onSubmit={() =>
        rename.mutate(
          { name: mount.name, to },
          {
            onSuccess: () => {
              onClose()
              // Stay in the same folder, under the new name.
              const [, first, ...rest] = dir.split('/')
              if (first === mount.name) void navigate({ to: '/files/$', params: { _splat: [to, ...rest].join('/') } })
            },
          },
        )
      }
    >
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoFocus />
      {problem && name !== mount.name && <p className="text-xs text-danger">{problem}</p>}
    </FormDialog>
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

