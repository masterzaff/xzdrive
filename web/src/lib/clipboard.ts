import { useSyncExternalStore } from 'react'

/** Items cut (Ctrl+X) or copied (Ctrl+C), waiting for Ctrl+V. */
export interface Clip {
  paths: string[]
  mode: 'cut' | 'copy'
}

const EMPTY: Clip = { paths: [], mode: 'cut' }
let clip: Clip = EMPTY
const listeners = new Set<() => void>()

export function setClip(paths: string[], mode: Clip['mode']) {
  clip = paths.length ? { paths, mode } : EMPTY
  listeners.forEach((l) => l())
}

export const clearClip = () => setClip([], 'cut')

export function useClip(): Clip {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => clip,
  )
}
