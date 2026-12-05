import createClient from 'openapi-fetch'
import type { components, paths } from './schema'

export type Entry = components['schemas']['Entry']
export type Mount = components['schemas']['Mount']
export type Status = components['schemas']['Status']
export type ApiError = components['schemas']['Error']
export type { components }

export const API_URL: string = import.meta.env.VITE_API_URL ?? 'http://localhost:8080'

// The web app is served from a CDN on a sibling subdomain; the session cookie
// lives on the API origin, so every request must include credentials.
export const api = createClient<paths>({ baseUrl: API_URL, credentials: 'include' })

/** Throws the API's error body so TanStack Query surfaces it. */
export function unwrap<T>(res: { data?: T; error?: unknown }): T {
  if (res.error !== undefined) throw res.error
  return res.data as T
}

export function errorMessage(err: unknown): string {
  if (err && typeof err === 'object' && 'message' in err) return String(err.message)
  return String(err)
}
