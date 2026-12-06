import { useSyncExternalStore } from 'react'
import { API_URL, api, errorMessage, unwrap, type Entry } from '../api/client'
import { queryClient } from './queryClient'

// Uploads run over the API's WebSocket transport: create a session, stream
// binary frames from the committed offset, wait for the server's ack after
// each frame, and reconnect (resuming from the server's offset) if the socket
// drops. The server then encrypts/uploads to the provider ("finalizing").

export type UploadState = 'queued' | 'uploading' | 'finalizing' | 'done' | 'error' | 'cancelled'

export interface Upload {
  key: number
  name: string
  dir: string
  path: string
  size: number
  sent: number
  state: UploadState
  encrypt?: boolean
  error?: string
  entry?: Entry
}

interface Internal {
  file: File
  sessionId?: string
  frame: number
  ws?: WebSocket
  cancelled?: boolean
}

const CONCURRENCY = 3
const FRAME = 4 << 20 // bytes per WebSocket frame (also capped by the server's chunkMax)
const MAX_RETRIES = 6

let items: Upload[] = []
const internals = new Map<number, Internal>()
const listeners = new Set<() => void>()
let nextKey = 1

function emit() {
  items = [...items]
  listeners.forEach((l) => l())
}

function update(key: number, patch: Partial<Upload>) {
  items = items.map((u) => (u.key === key ? { ...u, ...patch } : u))
  listeners.forEach((l) => l())
}

const get = (key: number) => items.find((u) => u.key === key)

export function useUploads(): Upload[] {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => items,
  )
}

/** Names among files that already exist in dir (per the cached listing). */
export function conflictsIn(dir: string, files: File[]): string[] {
  const existing = new Set((queryClient.getQueryData<Entry[]>(['list', dir]) ?? []).map((e) => e.name))
  return files.filter((f) => existing.has(f.name)).map((f) => f.name)
}

const joinPath = (dir: string, name: string) => (dir === '/' ? '' : dir) + '/' + name

/** Queues files for upload into dir (a virtual path like "/disk/photos"). */
export function enqueue(dir: string, files: File[]) {
  for (const file of files) {
    const key = nextKey++
    internals.set(key, { file, frame: FRAME })
    items.push({ key, name: file.name, dir, path: joinPath(dir, file.name), size: file.size, sent: 0, state: 'queued' })
  }
  emit()
  pump()
}

function pump() {
  const running = items.filter((u) => u.state === 'uploading').length
  const next = items.filter((u) => u.state === 'queued').slice(0, CONCURRENCY - running)
  for (const u of next) void run(u.key)
}

async function run(key: number) {
  const it = internals.get(key)
  const u = get(key)
  if (!it || !u) return
  update(key, { state: 'uploading', error: undefined })
  try {
    if (!it.sessionId) {
      const s = unwrap(
        await api.POST('/v1/uploads', {
          body: { path: u.path, size: u.size, modTime: new Date(it.file.lastModified || Date.now()).toISOString() },
        }),
      )
      it.sessionId = s.id
      it.frame = Math.min(FRAME, s.chunkMax)
      update(key, { encrypt: s.encrypt })
      if (s.state === 'done' && s.entry) return finish(key, s.entry)
    }
    let attempt = 0
    for (;;) {
      if (it.cancelled) return
      try {
        const entry = await transfer(key, it)
        return finish(key, entry)
      } catch (err) {
        if (it.cancelled) return
        if (!(err instanceof Disconnected) || ++attempt > MAX_RETRIES) throw err
        await sleep(Math.min(1000 * 2 ** attempt, 15_000))
      }
    }
  } catch (err) {
    if (!it.cancelled) update(key, { state: 'error', error: errorMessage(err) })
  } finally {
    pump()
  }
}

class Disconnected extends Error {}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

/** One WebSocket connection; resolves with the stored entry. */
function transfer(key: number, it: Internal): Promise<Entry> {
  return new Promise((resolve, reject) => {
    const url = API_URL.replace(/^http/, 'ws') + `/v1/uploads/${it.sessionId}/ws`
    const ws = new WebSocket(url)
    it.ws = ws
    let settled = false
    const done = (fn: () => void) => {
      if (settled) return
      settled = true
      fn()
      ws.close()
    }

    const sendFrom = (offset: number) => {
      if (offset >= it.file.size) return
      ws.send(it.file.slice(offset, Math.min(offset + it.frame, it.file.size)))
    }

    ws.onmessage = (ev) => {
      let msg: { offset?: number; state?: string; done?: boolean; entry?: Entry; error?: string }
      try {
        msg = JSON.parse(String(ev.data))
      } catch {
        return
      }
      if (msg.error) return done(() => reject(new Error(msg.error)))
      if (msg.done && msg.entry) return done(() => resolve(msg.entry!))
      if (msg.state === 'finalizing') return update(key, { state: 'finalizing', sent: it.file.size })
      if (msg.offset != null) {
        update(key, { sent: msg.offset, state: msg.offset >= it.file.size ? 'finalizing' : 'uploading' })
        sendFrom(msg.offset)
      }
    }
    ws.onclose = (ev) => {
      if (settled) return
      settled = true
      // 1008 = server refused (e.g. another transfer owns the session).
      reject(ev.code === 1008 ? new Error(ev.reason || 'upload refused') : new Disconnected('connection lost'))
    }
  })
}

function finish(key: number, entry: Entry) {
  update(key, { state: 'done', sent: get(key)?.size ?? 0, entry, encrypt: entry.encrypted })
  const u = get(key)
  if (u) {
    queryClient.invalidateQueries({ queryKey: ['list', u.dir] })
    queryClient.invalidateQueries({ queryKey: ['recent'] })
  }
  internals.delete(key)
}

export function cancel(key: number) {
  const it = internals.get(key)
  const u = get(key)
  if (!it || !u || u.state === 'done') return
  it.cancelled = true
  it.ws?.close()
  update(key, { state: 'cancelled' })
  if (it.sessionId && u.state !== 'finalizing') {
    void api.DELETE('/v1/uploads/{id}', { params: { path: { id: it.sessionId } } })
  }
  pump()
}

export function retry(key: number) {
  const it = internals.get(key)
  if (!it) return
  it.cancelled = false
  if (get(key)?.state === 'cancelled') it.sessionId = undefined
  update(key, { state: 'queued' })
  pump()
}

/** Removes finished, failed and cancelled uploads from the list. */
export function clearFinished() {
  items = items.filter((u) => u.state === 'queued' || u.state === 'uploading' || u.state === 'finalizing')
  for (const key of internals.keys()) if (!get(key)) internals.delete(key)
  emit()
}

// Warn before closing the tab mid-upload (the server keeps the session, but
// the browser can't resume a File after a reload).
window.addEventListener('beforeunload', (ev) => {
  if (items.some((u) => u.state === 'uploading' || u.state === 'queued')) ev.preventDefault()
})
