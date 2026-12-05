import { createContext, useContext } from 'react'
import type { Entry, Mount } from '../api/client'

/** Dialogs any component can ask the shell to open. */
export type DialogRequest =
  | { kind: 'mkdir'; dir: string }
  | { kind: 'rename'; entry: Entry }
  | { kind: 'delete'; entry: Entry }
  | { kind: 'addDrive' }
  | { kind: 'detach'; mount: Mount }

export const DialogContext = createContext<(d: DialogRequest) => void>(() => {})

export function useOpenDialog() {
  return useContext(DialogContext)
}
