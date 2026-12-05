import { createContext, useContext } from 'react'
import type { Entry, Mount } from '../api/client'
import { conflictsIn, enqueue } from './uploads'

/** Dialogs any component can ask the shell to open. */
export type DialogRequest =
  | { kind: 'mkdir'; dir: string }
  | { kind: 'rename'; entry: Entry }
  | { kind: 'delete'; entry: Entry }
  | { kind: 'addDrive' }
  | { kind: 'detach'; mount: Mount }
  | { kind: 'replace'; dir: string; files: File[]; conflicts: string[] }

export const DialogContext = createContext<(d: DialogRequest) => void>(() => {})

export function useOpenDialog() {
  return useContext(DialogContext)
}

/** Uploads files into dir, asking first if any would replace existing files. */
export function useUploadFiles() {
  const open = useOpenDialog()
  return (dir: string, files: File[]) => {
    const conflicts = conflictsIn(dir, files)
    if (conflicts.length) open({ kind: 'replace', dir, files, conflicts })
    else enqueue(dir, files)
  }
}
