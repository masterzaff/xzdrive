import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type components } from '../api/client'
import { baseName, parentOf } from './actions'
import { isWithin } from './names'
import { queryClient } from './queryClient'

export type Job = components['schemas']['Job']
export type TransferItem = components['schemas']['TransferItem']
export interface TransferParams {
  move?: boolean
  items: TransferItem[]
}

export const isActive = (j: Job) => j.state === 'queued' || j.state === 'running'

// Jobs seen queued or running in this tab: they stay in the activity panel
// once finished, and their ending is announced once.
const watched = new Set<string>()
const announced = new Set<string>()
export const isWatched = (id: string) => watched.has(id)

// The file each running job was on at the last poll: when it moves on, that
// file is finished and its folder's listing is refreshed (so a lock appears
// as each file gets encrypted, not only at the end).
const lastCurrent = new Map<string, string>()

function notice(jobs: Job[]) {
  let changed = false
  for (const j of jobs) {
    const prev = lastCurrent.get(j.id)
    const cur = j.progress.current ?? ''
    if (prev && prev !== cur) void queryClient.invalidateQueries({ queryKey: ['list', parentOf(prev)] })
    if (cur) lastCurrent.set(j.id, cur)
    else lastCurrent.delete(j.id)
    if (isActive(j)) {
      watched.add(j.id)
      continue
    }
    if (!watched.has(j.id) || announced.has(j.id)) continue
    announced.add(j.id)
    changed = true
    const { title, dest } = describeJob(j)
    const skipped = skippedSummary(j)
    if (j.state === 'done')
      toast.success(dest ? `${title} to ${baseName(dest)}` : title, skipped ? { description: `${skipped}. See Activity.` } : undefined)
    else if (j.state === 'failed') toast.error(`${title} failed`, { description: j.reason })
  }
  if (changed) {
    for (const k of ['list', 'search', 'favorites', 'recent', 'policy', 'backups']) void queryClient.invalidateQueries({ queryKey: [k] })
  }
}

/** Background jobs; polled quickly while any is active. */
export function useJobs() {
  return useQuery({
    queryKey: ['jobs'],
    queryFn: async () => {
      const jobs = unwrap(await api.GET('/v1/jobs'))
      notice(jobs)
      return jobs
    },
    refetchInterval: (q) => ((q.state.data ?? []).some(isActive) ? 1000 : 30_000),
  })
}

const plural = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

export interface ConvertParams {
  paths: string[]
  encrypt: boolean
  setPolicy?: boolean
}

export function convertOf(j: Job): ConvertParams {
  return (j.params ?? { paths: [], encrypt: true }) as unknown as ConvertParams
}

export function transferOf(j: Job): TransferParams {
  return (j.params ?? { items: [] }) as unknown as TransferParams
}

/** "Copying “a.txt”" / "Moved 3 items", for a job in its current state. */
export function describeJob(j: Job): { title: string; dest: string } {
  const ongoing = j.state === 'running' || j.state === 'queued'
  if (j.kind === 'backup') {
    return { title: j.state === 'done' ? 'Backed up xzdrive' : ongoing ? 'Backing up xzdrive' : 'Back up xzdrive', dest: '' }
  }
  if (j.kind === 'convert') {
    const c = convertOf(j)
    const what = c.paths.length === 1 ? `“${baseName(c.paths[0])}”` : plural(c.paths.length, 'item')
    const verb = c.encrypt ? (j.state === 'done' ? 'Encrypted' : ongoing ? 'Encrypting' : 'Encrypt') : j.state === 'done' ? 'Decrypted' : ongoing ? 'Decrypting' : 'Decrypt'
    return { title: `${verb} ${what}`, dest: '' }
  }
  const p = transferOf(j)
  const what = p.items.length === 1 ? `“${baseName(p.items[0].from)}”` : plural(p.items.length, 'item')
  const dests = new Set(p.items.map((i) => parentOf(i.to)))
  const dest = dests.size === 1 ? [...dests][0] : ''
  const verb = p.move
    ? j.state === 'done'
      ? 'Moved'
      : j.state === 'running' || j.state === 'queued'
        ? 'Moving'
        : 'Move'
    : j.state === 'done'
      ? 'Copied'
      : j.state === 'running' || j.state === 'queued'
        ? 'Copying'
        : 'Copy'
  return { title: `${verb} ${what}`, dest }
}

let showPanel: (() => void) | undefined
/** Lets the activity panel open itself when a job starts. */
export const onJobStarted = (fn: () => void) => {
  showPanel = fn
}

export async function startTransfer(params: TransferParams) {
  try {
    const job = unwrap(await api.POST('/v1/jobs/transfer', { body: params }))
    watched.add(job.id)
    queryClient.setQueryData<Job[]>(['jobs'], (js) => [job, ...(js ?? [])])
    showPanel?.()
    return job
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

export async function startConvert(params: ConvertParams) {
  try {
    const job = unwrap(await api.POST('/v1/jobs/convert', { body: params }))
    watched.add(job.id)
    queryClient.setQueryData<Job[]>(['jobs'], (js) => [job, ...(js ?? [])])
    showPanel?.()
    return job
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

export async function startBackup() {
  try {
    const job = unwrap(await api.POST('/v1/backups/run'))
    watched.add(job.id)
    queryClient.setQueryData<Job[]>(['jobs'], (js) => [job, ...(js ?? []).filter((x) => x.id !== job.id)])
    showPanel?.()
    return job
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

export function useJobActions() {
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: ['jobs'] })
  const run = async (f: () => Promise<{ error?: unknown }>) => {
    try {
      unwrap(await f())
    } catch (err) {
      toast.error(errorMessage(err))
    }
    await refresh()
  }
  return {
    cancel: (id: string) => run(() => api.POST('/v1/jobs/{id}/cancel', { params: { path: { id } } })),
    retry: (id: string) => run(() => api.POST('/v1/jobs/{id}/retry', { params: { path: { id } } })),
    remove: (id: string) => run(() => api.DELETE('/v1/jobs/{id}', { params: { path: { id } } })),
    clear: () => run(() => api.DELETE('/v1/jobs')),
  }
}

/** What an active encrypt/decrypt job is doing to one path. */
export interface ConvertState {
  encrypt: boolean
  /** working: on it now (pct for a file, null for a folder it's inside);
   *  waiting: queued, or not reached yet. */
  phase: 'working' | 'waiting'
  pct: number | null
}

/** Paths that active encrypt/decrypt jobs are working on or will reach. */
export function useConverting(): ReadonlyMap<string, ConvertState> {
  const jobs = useJobs().data
  return useMemo(() => {
    const out = new Map<string, ConvertState>()
    for (const j of jobs ?? []) {
      if (j.kind !== 'convert' || !isActive(j)) continue
      const { paths, encrypt } = convertOf(j)
      const cur = j.state === 'running' ? (j.progress.current ?? '') : ''
      const at = cur ? paths.findIndex((p) => isWithin(cur, p)) : -1
      paths.forEach((p, i) => {
        // Items before the one being worked on are finished.
        if (at >= 0 && i < at) return
        out.set(p, { encrypt, phase: i === at ? 'working' : 'waiting', pct: null })
      })
      if (cur) {
        const size = j.progress.currentBytes ?? 0
        out.set(cur, { encrypt, phase: 'working', pct: size ? Math.round(((j.progress.currentDone ?? 0) / size) * 100) : null })
      }
    }
    return out
  }, [jobs])
}

/** "3 files skipped (2 gone, 1 damaged)", or '' when none were. */
export function skippedSummary(j: Job): string {
  const n = j.progress.skippedCount ?? 0
  if (!n) return ''
  const list = j.progress.skipped ?? []
  const gone = list.filter((s) => s.why === 'gone').length
  const damaged = list.length - gone
  // The list is capped: say why only when it's complete.
  let why = ''
  if (list.length === n) why = gone && damaged ? ` (${gone} gone, ${damaged} damaged)` : gone ? ': gone before their turn' : ': unreadable'
  return `${n} ${n === 1 ? 'file' : 'files'} skipped${why}`
}

/** One line per skipped file, for a tooltip. */
export function skippedList(j: Job): string {
  const list = j.progress.skipped ?? []
  const more = (j.progress.skippedCount ?? 0) - list.length
  return [...list.map((s) => `${s.path} (${s.why})`), ...(more > 0 ? [`…and ${more} more`] : [])].join('\n')
}
