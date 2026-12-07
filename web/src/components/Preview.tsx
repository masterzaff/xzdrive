import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight, Download, ExternalLink, FileQuestion, FileWarning, ImageOff, Lock, Music, X } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { useEffect, useState, type ReactNode } from 'react'
import { api, errorMessage, unwrap } from '../api/client'
import { openFile } from '../lib/actions'
import type { PreviewItem } from '../lib/dialogs'
import { formatDate, formatSize } from '../lib/format'
import { useStatus } from '../lib/hooks'
import { previewKind, serverMessage, TEXT_LIMIT, thumbUrl, whyUnviewable } from '../lib/preview'
import { Spinner } from '../lib/ui'

// Signed links last hours; reuse one per file while the viewer is open.
const linkQuery = (path: string) => ({
  queryKey: ['link', path],
  queryFn: async () => unwrap(await api.POST('/v1/fs/link', { body: { path, download: false } })).url,
  staleTime: 30 * 60_000,
})

const barBtn =
  'inline-flex size-9 items-center justify-center rounded-md text-white/80 hover:bg-white/10 hover:text-white focus-visible:outline-2 focus-visible:outline-white'

/** Full-screen viewer for files, stepping through the folder with ← and →. */
export function PreviewDialog({ items, index, onClose }: { items: PreviewItem[]; index: number; onClose: () => void }) {
  const [i, setI] = useState(index)
  const item = items[i]
  const qc = useQueryClient()
  const locked = useStatus().data?.encryption !== 'unlocked'
  const blocked = !!item.encrypted && locked
  const kind = previewKind(item.path)
  const link = useQuery({ ...linkQuery(item.path), enabled: !blocked && kind !== 'none' })

  const go = (d: number) => setI((n) => (n + d + items.length) % items.length)

  // Have the neighbours' links ready so stepping through is instant.
  useEffect(() => {
    for (const d of [1, -1]) {
      const n = items[(i + d + items.length) % items.length]
      if (n && n !== item && previewKind(n.path) !== 'none' && !(n.encrypted && locked)) void qc.prefetchQuery(linkQuery(n.path))
    }
  }, [i, items, item, locked, qc])

  const meta = [item.size != null && item.size >= 0 ? formatSize(item.size) : '', item.modTime ? formatDate(item.modTime) : '']
    .filter(Boolean)
    .join(' · ')

  let body: ReactNode
  if (blocked) {
    body = <Notice icon={<Lock />} title="This file is encrypted" text="Unlock encryption to preview it." />
  } else if (kind === 'none') {
    body = (
      <Notice
        icon={<FileQuestion />}
        title="No preview for this kind of file"
        text="Download it or open it in a new tab."
        action={<LightButton onClick={() => void openFile(item.path, true)}>Download</LightButton>}
      />
    )
  } else if (link.isError) {
    body = <Notice icon={<FileQuestion />} title="Couldn’t open this file" text={errorMessage(link.error)} />
  } else if (!link.data) {
    body = <Spinner className="size-7 text-white/70" />
  } else {
    body = <Body key={item.path} item={item} kind={kind} url={link.data} />
  }

  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/90" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed inset-0 z-50 flex flex-col text-white focus:outline-none"
          onKeyDown={(ev) => {
            if (items.length < 2 || (ev.target as HTMLElement).closest('video, audio')) return
            if (ev.key === 'ArrowRight') go(1)
            else if (ev.key === 'ArrowLeft') go(-1)
            else return
            ev.preventDefault()
          }}
        >
          <header className="flex h-14 shrink-0 items-center gap-2 px-3 sm:px-4">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="truncate text-sm font-medium" title={item.name}>
                {item.encrypted && <Lock className="mr-1.5 inline size-3.5 text-white/60" aria-label="Encrypted" />}
                {item.name}
              </Dialog.Title>
              <p className="truncate font-mono text-xs text-white/60">
                {items.length > 1 && `${i + 1} of ${items.length}`}
                {items.length > 1 && meta && ' · '}
                {meta}
              </p>
            </div>
            <button className={barBtn} aria-label="Open in new tab" title="Open in new tab" disabled={blocked} onClick={() => void openFile(item.path, false)}>
              <ExternalLink className="size-4" />
            </button>
            <button className={barBtn} aria-label="Download" title="Download" disabled={blocked} onClick={() => void openFile(item.path, true)}>
              <Download className="size-4" />
            </button>
            <Dialog.Close className={barBtn} aria-label="Close" title="Close (Esc)">
              <X className="size-5" />
            </Dialog.Close>
          </header>
          <div className="relative flex min-h-0 flex-1 items-center justify-center px-2 pb-4 sm:px-16">
            {body}
            {items.length > 1 && (
              <>
                <button
                  aria-label="Previous"
                  title="Previous (←)"
                  onClick={() => go(-1)}
                  className="absolute top-1/2 left-2 flex size-11 -translate-y-1/2 items-center justify-center rounded-full bg-black/40 text-white/80 hover:bg-black/60 hover:text-white sm:left-3"
                >
                  <ChevronLeft className="size-6" />
                </button>
                <button
                  aria-label="Next"
                  title="Next (→)"
                  onClick={() => go(1)}
                  className="absolute top-1/2 right-2 flex size-11 -translate-y-1/2 items-center justify-center rounded-full bg-black/40 text-white/80 hover:bg-black/60 hover:text-white sm:right-3"
                >
                  <ChevronRight className="size-6" />
                </button>
              </>
            )}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function Body({ item, kind, url }: { item: PreviewItem; kind: ReturnType<typeof previewKind>; url: string }) {
  const [failed, setFailed] = useState(false)
  const [loaded, setLoaded] = useState(false)
  // When it doesn't load, ask the server why (a damaged file, a key it doesn't
  // have…). A PDF frame would show the error as raw text, so it's asked first.
  const why = useQuery({
    queryKey: ['why', url],
    queryFn: () => whyUnviewable(url),
    enabled: failed || kind === 'pdf',
    staleTime: Infinity,
  })
  const broken = (msg: string) => (
    <Notice
      icon={kind === 'image' ? <ImageOff /> : <FileWarning />}
      title={kind === 'image' ? 'Couldn’t show this image' : kind === 'video' || kind === 'audio' ? 'Couldn’t play this file' : 'Couldn’t open this file'}
      text={msg}
    />
  )
  const fallback = (
    <Notice
      icon={<FileQuestion />}
      title="The browser can’t show this file"
      text="Its format may not be supported here. Download it to open it with another app."
      action={<LightButton onClick={() => void openFile(item.path, true)}>Download</LightButton>}
    />
  )
  if (why.data) return broken(why.data)
  if (failed) return why.isPending ? <Spinner className="size-7 text-white/70" /> : fallback
  switch (kind) {
    case 'image':
      return (
        <div className="relative flex size-full items-center justify-center">
          {/* The cached thumbnail shows at once; the full image replaces it. */}
          {!loaded && item.version !== undefined && !item.encrypted && (
            <img src={thumbUrl(item, 512)} alt="" aria-hidden className="absolute max-h-full max-w-full object-contain blur-sm" />
          )}
          {!loaded && <Spinner className="absolute size-7 text-white/70" />}
          <img
            src={url}
            alt={item.name}
            onLoad={() => setLoaded(true)}
            onError={() => setFailed(true)}
            className={`relative max-h-full max-w-full object-contain transition-opacity ${loaded ? 'opacity-100' : 'opacity-0'}`}
          />
        </div>
      )
    case 'video':
      return <video src={url} controls autoPlay playsInline onError={() => setFailed(true)} className="max-h-full max-w-full bg-black" />
    case 'audio':
      return (
        <div className="flex w-full max-w-md flex-col items-center gap-6">
          <div className="flex size-32 items-center justify-center rounded-2xl bg-white/10">
            <Music className="size-12 text-white/70" aria-hidden />
          </div>
          <audio src={url} controls autoPlay onError={() => setFailed(true)} className="w-full" />
        </div>
      )
    case 'pdf':
      if (why.isPending) return <Spinner className="size-7 text-white/70" />
      return <iframe src={url} title={item.name} className="size-full max-w-5xl rounded-md bg-white" />
    case 'text':
      return <TextBody item={item} url={url} />
    default:
      return fallback
  }
}

function TextBody({ item, url }: { item: PreviewItem; url: string }) {
  const text = useQuery({
    queryKey: ['previewText', item.path, item.version ?? ''],
    queryFn: async () => {
      const res = await fetch(url, { headers: { Range: `bytes=0-${TEXT_LIMIT - 1}` } })
      if (!res.ok) throw new Error(await serverMessage(res))
      const buf = new Uint8Array(await res.arrayBuffer())
      if (buf.subarray(0, 8000).includes(0)) return null // binary
      return new TextDecoder().decode(buf)
    },
    staleTime: 5 * 60_000,
  })
  if (text.isPending) return <Spinner className="size-7 text-white/70" />
  if (text.isError) return <Notice icon={<FileQuestion />} title="Couldn’t load the text" text={errorMessage(text.error)} />
  if (text.data === null)
    return (
      <Notice
        icon={<FileQuestion />}
        title="This doesn’t look like text"
        text="Download it to open it with another app."
        action={<LightButton onClick={() => void openFile(item.path, true)}>Download</LightButton>}
      />
    )
  const cut = (item.size ?? 0) > TEXT_LIMIT
  return (
    <div className="flex size-full max-w-5xl flex-col overflow-hidden rounded-md bg-surface text-fg">
      <pre data-native-menu className="min-h-0 flex-1 overflow-auto p-4 font-mono text-[13px] leading-5 whitespace-pre-wrap break-words select-text">
        {text.data}
      </pre>
      {cut && (
        <p className="border-t border-line px-4 py-2 text-xs text-muted">
          Showing the first {formatSize(TEXT_LIMIT)} of {formatSize(item.size ?? 0)}. Download for the rest.
        </p>
      )}
    </div>
  )
}

function Notice({ icon, title, text, action }: { icon: ReactNode; title: string; text: string; action?: ReactNode }) {
  return (
    <div className="flex max-w-sm flex-col items-center gap-3 text-center">
      <div className="flex size-16 items-center justify-center rounded-full bg-white/10 text-white/70 [&>svg]:size-7">{icon}</div>
      <p className="font-medium">{title}</p>
      <p className="text-sm text-white/60">{text}</p>
      {action}
    </div>
  )
}

function LightButton({ onClick, children }: { onClick: () => void; children: ReactNode }) {
  return (
    <button onClick={onClick} className="mt-1 inline-flex h-9 items-center gap-2 rounded-md bg-white px-4 text-sm font-medium text-black hover:bg-white/90">
      <Download className="size-4" />
      {children}
    </button>
  )
}
