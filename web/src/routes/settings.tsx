import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleAlert, CircleCheck, FolderPlus, HardDrive, Server, ShieldCheck, X } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type components } from '../api/client'
import { EncryptionSettings } from '../components/EncryptionSettings'
import { PickFolderDialog } from '../components/TransferDialogs'
import { formatDate, formatSize } from '../lib/format'
import { useStatus } from '../lib/hooks'
import { isActive, startBackup, useJobs } from '../lib/jobs'
import { Button, ErrorText, IconButton, Spinner } from '../lib/ui'

type Settings = components['schemas']['Settings']
type Verified = { ok: boolean; error?: string; file?: string; createdAt?: string; sameServerKey?: boolean }

const inputCls =
  'h-9 rounded-md border border-line bg-surface px-3 text-sm outline-none transition focus:border-muted focus:ring-2 focus:ring-line'

const schedules = [
  [6, 'Every 6 hours'],
  [12, 'Every 12 hours'],
  [24, 'Every 24 hours'],
  ['daily', 'Every day at…'],
  [48, 'Every 2 days'],
  [168, 'Every week'],
] as const

const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone

export function SettingsPage() {
  const settings = useQuery({ queryKey: ['settings'], queryFn: async () => unwrap(await api.GET('/v1/settings')) })
  if (!settings.data)
    return (
      <Frame>
        {settings.isError ? (
          <ErrorText error={settings.error} />
        ) : (
          <div className="flex justify-center p-16 text-muted">
            <Spinner className="size-6" />
          </div>
        )}
      </Frame>
    )
  return <SettingsForm saved={settings.data} />
}

function SettingsForm({ saved: savedAll }: { saved: Settings }) {
  const qc = useQueryClient()
  const jobs = useJobs()
  const backingUp = (jobs.data ?? []).find((j) => j.kind === 'backup' && isActive(j))
  const status = useQuery({
    queryKey: ['backups'],
    queryFn: async () => unwrap(await api.GET('/v1/backups')),
    refetchInterval: backingUp ? 2000 : 60_000,
  })
  // Refresh the outcomes once a backup finishes.
  const wasBackingUp = useRef(false)
  useEffect(() => {
    if (wasBackingUp.current && !backingUp) void qc.invalidateQueries({ queryKey: ['backups'] })
    wasBackingUp.current = !!backingUp
  }, [backingUp, qc])

  const [draft, setDraft] = useState<Settings>(savedAll)
  const save = useMutation({
    mutationFn: async (s: Settings) => unwrap(await api.PUT('/v1/settings', { body: s })),
    onSuccess: (s) => {
      qc.setQueryData(['settings'], s)
      setDraft(s)
      void qc.invalidateQueries({ queryKey: ['backups'] })
      toast.success('Settings saved')
    },
  })
  const [picking, setPicking] = useState(false)
  const locked = useStatus().data?.encryption !== 'unlocked'

  const b = draft.backup
  const setB = (patch: Partial<Settings['backup']>) => setDraft({ ...draft, backup: { ...b, ...patch } })
  const dirty = JSON.stringify(draft) !== JSON.stringify(savedAll)
  const targets = [...(b.server ? ['server'] : []), ...b.drives]
  const saved = savedAll.backup
  const savedTargets = [...(saved.server ? ['server'] : []), ...saved.drives]

  return (
    <Frame
      actions={
        <>
          {dirty && (
            <Button variant="ghost" onClick={() => setDraft(savedAll)}>
              Discard
            </Button>
          )}
          <Button disabled={!dirty || save.isPending} onClick={() => save.mutate(draft)}>
            {save.isPending && <Spinner />}
            Save
          </Button>
        </>
      }
    >
      {save.isError && <ErrorText error={save.error} />}

      <EncryptionSettings />

      <Section
        title="Backups"
        text="xzdrive’s own data: drives and their sign-ins, folder encryption settings, favorites, trash and app passwords. Files stay on the drives and aren’t part of it. Backups are encrypted with your master key, so they open only with your passphrase."
      >
        <label className="flex items-center gap-3 text-sm">
          <input type="checkbox" checked={b.enabled} onChange={(e) => setB({ enabled: e.target.checked })} className="size-4 accent-fg" />
          <span className="font-medium">Back up automatically</span>
        </label>
        <div className="flex flex-wrap items-center gap-x-6 gap-y-3 pl-7 text-sm">
          <label className="flex items-center gap-2">
            <span className="text-muted">How often</span>
            <select
              className={inputCls}
              disabled={!b.enabled}
              value={b.schedule === 'daily' ? 'daily' : b.everyHours}
              onChange={(e) =>
                e.target.value === 'daily'
                  ? setB({ schedule: 'daily', timeZone: b.timeZone || browserZone })
                  : setB({ schedule: 'interval', everyHours: Number(e.target.value) })
              }
            >
              {!schedules.some(([h]) => h === b.everyHours) && <option value={b.everyHours}>Every {b.everyHours} hours</option>}
              {schedules.map(([h, label]) => (
                <option key={h} value={h}>
                  {label}
                </option>
              ))}
            </select>
          </label>
          {b.schedule === 'daily' && (
            <label className="flex items-center gap-2">
              <input
                type="time"
                required
                className={inputCls}
                disabled={!b.enabled}
                value={b.dailyAt}
                onChange={(e) => e.target.value && setB({ dailyAt: e.target.value, timeZone: browserZone })}
              />
              <span className="text-muted">{(b.timeZone || 'server time').replace(/_/g, ' ')}</span>
            </label>
          )}
          <label className="flex items-center gap-2">
            <span className="text-muted">Keep the newest</span>
            <input
              type="number"
              min={1}
              max={100}
              className={`${inputCls} w-20`}
              value={b.keep}
              onChange={(e) => setB({ keep: Number(e.target.value) })}
            />
            <span className="text-muted">in each place</span>
          </label>
        </div>

        <div>
          <h3 className="mb-2 text-sm font-medium">Where</h3>
          <ul className="divide-y divide-line overflow-hidden rounded-lg border border-line">
            <TargetRow
              icon={<Server />}
              name="Server folder"
              detail={status.data?.serverDir}
              target="server"
              saved={savedTargets.includes('server')}
              status={status.data?.targets.server}
              locked={locked}
              control={<input type="checkbox" aria-label="Back up to the server folder" checked={b.server} onChange={(e) => setB({ server: e.target.checked })} className="size-4 accent-fg" />}
            />
            {b.drives.map((d) => (
              <TargetRow
                key={d}
                icon={<HardDrive />}
                name={d}
                target={d}
                saved={savedTargets.includes(d)}
                status={status.data?.targets[d]}
                locked={locked}
                control={
                  <IconButton label={`Stop backing up to ${d}`} onClick={() => setB({ drives: b.drives.filter((x) => x !== d) })}>
                    <X className="size-4" />
                  </IconButton>
                }
              />
            ))}
            <li>
              <button
                onClick={() => setPicking(true)}
                disabled={b.drives.length >= 10}
                className="flex h-11 w-full items-center gap-3 px-4 text-left text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-50"
              >
                <FolderPlus className="size-4" aria-hidden />
                Add a folder on a drive…
              </button>
            </li>
          </ul>
          {targets.length === 0 && <p className="mt-2 text-sm text-danger">Choose at least one place, or backups have nowhere to go.</p>}
        </div>

        <div className="flex flex-wrap items-center gap-3">
          <Button
            variant="plain"
            disabled={!!backingUp || dirty || savedTargets.length === 0}
            title={dirty ? 'Save your changes first' : undefined}
            onClick={() => void startBackup()}
          >
            {backingUp && <Spinner />}
            {backingUp ? 'Backing up…' : 'Back up now'}
          </Button>
          <span className="text-sm text-muted">
            {locked
              ? 'Backups wait while encryption is locked.'
              : saved.enabled && status.data?.nextAt
                ? `Next automatic backup ${formatDate(status.data.nextAt)}.`
                : 'Automatic backups are off.'}
          </span>
        </div>

        <details className="rounded-lg border border-line px-4 py-3 text-sm">
          <summary className="cursor-pointer font-medium">Restoring a backup</summary>
          <div className="mt-2 space-y-2 text-muted">
            <p>
              On a new server, choose <span className="font-medium text-fg">Restore from a backup</span> on the setup screen and upload the
              file. To replace an existing server’s data, stop it and run this with the same data folder settings:
            </p>
            <pre className="overflow-x-auto rounded-md bg-sunken px-3 py-2 font-mono text-xs text-fg select-text" data-native-menu>
              xzdrive restore xzdrive-…backup.xzd
            </pre>
            <p>
              It asks for the encryption passphrase you had when the backup was made. If you changed it since, add{' '}
              <code className="font-mono text-xs">-kit</code> with your current recovery kit and use the current passphrase. Search
              rebuilds by itself; turn automatic unlock back on above if you used it.
            </p>
          </div>
        </details>
      </Section>

      <Section title="Background jobs" text="Copies, moves between drives, encryption changes and backups try again on their own when something goes wrong (waiting longer each time, up to 30 minutes).">
        <label className="flex items-center gap-2 text-sm">
          <span className="text-muted">Give up after</span>
          <input
            type="number"
            min={1}
            max={20}
            className={`${inputCls} w-20`}
            value={draft.jobs.maxAttempts}
            onChange={(e) => setDraft({ ...draft, jobs: { maxAttempts: Number(e.target.value) } })}
          />
          <span className="text-muted">attempts</span>
        </label>
      </Section>

      {picking && (
        <PickFolderDialog
          title="Back up to a folder"
          action="Back up here"
          onClose={() => setPicking(false)}
          onPick={(d) => !b.drives.includes(d) && setB({ drives: [...b.drives, d] })}
        />
      )}
    </Frame>
  )
}

function Frame({ actions, children }: { actions?: ReactNode; children: ReactNode }) {
  return (
    <div className="mx-auto max-w-3xl px-4 pt-6 pb-10 sm:px-6">
      <div className="mt-2 mb-6 flex items-center gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">Settings</h1>
        <div className="flex-1" />
        {actions}
      </div>
      <div className="space-y-10">{children}</div>
    </div>
  )
}

function Section({ title, text, children }: { title: string; text: string; children: ReactNode }) {
  return (
    <section className="space-y-4">
      <div>
        <h2 className="text-lg font-semibold">{title}</h2>
        <p className="mt-1 text-sm text-muted">{text}</p>
      </div>
      {children}
    </section>
  )
}

function TargetRow({
  icon,
  name,
  detail,
  target,
  saved,
  status,
  locked,
  control,
}: {
  icon: ReactNode
  name: string
  detail?: string
  target: string
  saved: boolean
  status?: components['schemas']['BackupTargetStatus']
  locked: boolean
  control: ReactNode
}) {
  const verify = useMutation({
    mutationFn: async () => unwrap(await api.POST('/v1/backups/verify', { body: { target } })) as Verified,
  })
  const failing = status?.error && (!status.okAt || (status.errorAt ?? '') > status.okAt)
  let line: ReactNode = <span className="text-muted">No backups yet</span>
  if (failing)
    line = (
      <span className="flex min-w-0 items-center gap-1.5 text-danger" title={status.error}>
        <CircleAlert className="size-3.5 shrink-0" aria-hidden />
        <span className="truncate">
          Failed {formatDate(status.errorAt!)}: {status.error}
        </span>
      </span>
    )
  else if (status?.okAt)
    line = (
      <span className="flex min-w-0 items-center gap-1.5 text-muted">
        <CircleCheck className="size-3.5 shrink-0 text-enc" aria-hidden />
        <span className="truncate">
          Backed up {formatDate(status.okAt)}
          {status.size ? ` · ${formatSize(status.size)}` : ''}
        </span>
      </span>
    )
  const v = verify.data
  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <span className="shrink-0 text-muted [&>svg]:size-4" aria-hidden>
        {icon}
      </span>
      <div className="min-w-0 flex-1 text-sm">
        <div className="truncate font-medium" title={name}>
          {name}
          {detail && <span className="ml-2 font-mono text-xs font-normal text-muted">{detail}</span>}
        </div>
        <div className="mt-0.5 text-xs">{line}</div>
        {verify.isError && <div className="mt-0.5 text-xs text-danger">{errorMessage(verify.error)}</div>}
        {v && (
          <div className={`mt-0.5 flex items-center gap-1.5 text-xs ${v.ok ? 'text-enc' : 'text-danger'}`}>
            {v.ok ? <ShieldCheck className="size-3.5 shrink-0" aria-hidden /> : <CircleAlert className="size-3.5 shrink-0" aria-hidden />}
            <span className="truncate" title={v.error}>
              {v.ok
                ? `Checked: the newest backup opens and its database is intact${v.sameServerKey ? '' : ' (made by another server)'}`
                : `The newest backup (${v.file}) can’t be restored: ${v.error}`}
            </span>
          </div>
        )}
      </div>
      {saved && (status?.okAt || status?.error) && (
        <Button
          variant="ghost"
          className="h-8 shrink-0 px-2 text-xs"
          disabled={verify.isPending || locked}
          title={locked ? 'Unlock encryption to check backups' : 'Read the newest backup back and check it'}
          onClick={() => verify.mutate()}
        >
          {verify.isPending && <Spinner className="size-3.5" />}
          Check
        </Button>
      )}
      {control}
    </li>
  )
}
