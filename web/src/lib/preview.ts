import { API_URL } from '../api/client'

/** How the in-app viewer shows a file. */
export type PreviewKind = 'image' | 'video' | 'audio' | 'pdf' | 'text' | 'none'

const KINDS: [PreviewKind, RegExp][] = [
  ['image', /\.(jpe?g|png|gif|webp|avif|bmp|ico)$/i],
  ['video', /\.(mp4|m4v|webm|mov|ogv|mkv)$/i],
  ['audio', /\.(mp3|m4a|aac|wav|ogg|oga|opus|flac|weba)$/i],
  ['pdf', /\.pdf$/i],
  // Shown as plain text. Active types (html, svg, js…) are text here too:
  // the server never serves them as a page.
  [
    'text',
    /(\.(txt|md|markdown|log|csv|tsv|json|jsonc|ya?ml|toml|ini|cfg|conf|env\.example|xml|html?|svg|css|scss|less|js|mjs|cjs|jsx|ts|tsx|go|py|rs|rb|php|java|kt|swift|c|h|cc|cpp|hpp|cs|sh|bash|zsh|fish|ps1|bat|sql|lua|pl|r|dart|vue|svelte|gradle|properties|srt|vtt|diff|patch|gitignore|dockerignore|editorconfig|tex|rst|org|nfo)|\/(Dockerfile|Makefile|LICENSE|README|CHANGELOG|Procfile|Caddyfile)[^/]*)$/i,
  ],
]

export function previewKind(path: string): PreviewKind {
  for (const [k, re] of KINDS) if (re.test(path)) return k
  return 'none'
}

/** Text previews read at most this much. */
export const TEXT_LIMIT = 1 << 20

/** Server-made thumbnail URL; the version makes the browser cache safe. */
export function thumbUrl(e: { path: string; version?: string }, size: number) {
  const q = new URLSearchParams({ path: e.path, size: String(size), v: e.version ?? '' })
  return `${API_URL}/v1/fs/thumb?${q}`
}

/**
 * Why a file's link doesn't load (a damaged file, or one encrypted with a key
 * this server doesn't have): the server's message, or null when it loads fine
 * and the browser just can't show it.
 */
export async function whyUnviewable(url: string): Promise<string | null> {
  try {
    const res = await fetch(url, { headers: { Range: 'bytes=0-0' } })
    if (res.ok) {
      void res.body?.cancel()
      return null
    }
    return await serverMessage(res)
  } catch {
    return 'Can’t reach the xzdrive server.'
  }
}

/** The message in an error response, capitalised, or a plain fallback. */
export async function serverMessage(res: Response): Promise<string> {
  const body: unknown = await res.json().catch(() => null)
  const msg =
    body && typeof body === 'object' && 'message' in body && typeof body.message === 'string' && body.message
      ? body.message
      : `The server answered ${res.status}`
  return msg.charAt(0).toUpperCase() + msg.slice(1)
}

