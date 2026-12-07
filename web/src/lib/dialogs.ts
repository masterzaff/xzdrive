import { createContext, useContext } from 'react'
import type { Entry, Mount } from '../api/client'

export interface Choice {
  value: string
  label: string
  hint?: string
}

export interface DuplicateGroup {
  name: string
  isDir: boolean
  count: number
}

/** A file the viewer can show; listings give the optional details. */
export interface PreviewItem {
  path: string
  name: string
  size?: number
  modTime?: string
  version?: string
  encrypted?: boolean
}

/** Dialogs any component can ask the shell to open. */
export type DialogRequest =
  | { kind: 'mkdir'; dir: string }
  | { kind: 'rename'; entry: Entry }
  | { kind: 'addDrive' }
  | { kind: 'webdav' }
  | { kind: 'detach'; mount: Mount }
  | { kind: 'renameDrive'; mount: Mount }
  | {
      // One question for every name clash in a batch ("apply to all").
      kind: 'conflict'
      title: string
      names: string[]
      choices: Choice[]
      confirmLabel: string
      onChoose: (value: string) => void
    }
  | { kind: 'moveTo'; paths: string[]; copy?: boolean }
  | { kind: 'convertMany'; items: Entry[] }
  | { kind: 'duplicates'; dir: string; groups: DuplicateGroup[] }
  | { kind: 'preview'; items: PreviewItem[]; index: number }

export const DialogContext = createContext<(d: DialogRequest) => void>(() => {})

export function useOpenDialog() {
  return useContext(DialogContext)
}
