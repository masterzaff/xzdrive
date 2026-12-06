import { useSyncExternalStore } from 'react'

// Items cut with Ctrl+X, waiting for Ctrl+V. (Copy arrives with jobs.)
let cut: string[] = []
const listeners = new Set<() => void>()

export function setCut(paths: string[]) {
  cut = paths
  listeners.forEach((l) => l())
}

export const getCut = () => cut

export function useCut(): string[] {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => cut,
  )
}
