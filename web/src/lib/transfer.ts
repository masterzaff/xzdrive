import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { baseName, parentOf } from './actions'
import { useOpenDialog } from './dialogs'
import { topNames, type PickedFile } from './folderdrop'
import { driveOf, isWithin, joinPath, uniqueName } from './names'
import { queryClient } from './queryClient'
import { startTransfer } from './jobs'
import { enqueueItems } from './uploads'

export type Resolution = 'keepBoth' | 'replace' | 'skip'

/** The folder's current entries, fresh from the server. */
async function entriesOf(dir: string): Promise<Entry[]> {
  return queryClient.fetchQuery({
    queryKey: ['list', dir],
    queryFn: async () => unwrap(await api.GET('/v1/fs/list', { params: { query: { path: dir } } })).entries,
    staleTime: 0,
  })
}

const plural = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

/** Uploads picked files (and folders) into dir, asking once about name clashes. */
export function useUploadFiles() {
  const open = useOpenDialog()
  return async (dir: string, picked: PickedFile[]) => {
    if (!picked.length) return
    let existing: Entry[]
    try {
      existing = await entriesOf(dir)
    } catch (err) {
      toast.error(errorMessage(err))
      return
    }
    const taken = new Set(existing.map((e) => e.name))
    const tops = topNames(picked)
    const clash = tops.filter((t) => taken.has(t.name))

    const go = (res: Resolution) => {
      const rename = new Map<string, string>()
      if (res === 'keepBoth') {
        const all = new Set([...taken, ...tops.map((t) => t.name)])
        for (const c of clash) {
          const n = uniqueName(c.name, all)
          all.add(n)
          rename.set(c.name, n)
        }
      }
      const skip = new Set(res === 'skip' ? clash.map((c) => c.name) : [])
      const list: { file: File; path: string }[] = []
      for (const { file, rel } of picked) {
        const parts = rel ? rel.split('/') : []
        const top = parts[0] ?? file.name
        if (skip.has(top)) continue
        const newTop = rename.get(top) ?? top
        const relPath = rel ? [newTop, ...parts.slice(1), file.name] : [newTop]
        list.push({ file, path: joinPath(dir, relPath.join('/')) })
      }
      enqueueItems(list)
    }
    if (!clash.length) return go('replace')
    open({
      kind: 'conflict',
      title: clash.length === 1 ? `“${clash[0].name}” already exists here` : `${clash.length} names already exist here`,
      names: clash.map((c) => c.name),
      confirmLabel: 'Upload',
      choices: [
        { value: 'keepBoth', label: 'Keep both', hint: `Upload as “${uniqueName(clash[0].name, taken)}”` },
        { value: 'replace', label: 'Replace', hint: 'Same-named files are overwritten; folders are merged' },
        { value: 'skip', label: 'Skip', hint: 'Upload only the rest' },
      ],
      onChoose: (v) => go(v as Resolution),
    })
  }
}

/** Plain files (no folders) as picked files. */
export const asPicked = (files: File[]): PickedFile[] => files.map((file) => ({ file, rel: '' }))

function useRefreshAfterMove() {
  const qc = useQueryClient()
  return () =>
    Promise.all(
      ['list', 'policy', 'favorites', 'recent', 'search'].map((k) => qc.invalidateQueries({ queryKey: [k] })),
    )
}

/**
 * Moves or copies items into dest, asking once about name clashes. A move
 * within one drive is a quick rename here (with Undo); copies and moves
 * between drives run as a background job.
 */
export function useTransfer() {
  const open = useOpenDialog()
  const refresh = useRefreshAfterMove()

  const moveAll = async (pairs: { from: string; to: string }[]) => {
    const done: typeof pairs = []
    for (const pr of pairs) {
      try {
        unwrap(await api.POST('/v1/fs/move', { body: pr }))
        done.push(pr)
      } catch (err) {
        toast.error(`Couldn’t move “${baseName(pr.from)}”: ${errorMessage(err)}`)
        break
      }
    }
    await refresh()
    return done
  }

  return async (paths: string[], dest: string, opts: { copy?: boolean } = {}) => {
    const copy = !!opts.copy
    const items = [...new Set(paths)].filter((p) => copy || parentOf(p) !== dest)
    if (!items.length) return
    if (dest === '/') return void toast.error('Pick a folder inside a drive.')
    if (items.some((p) => p.split('/').length === 2)) return void toast.error(`Drives themselves can’t be ${copy ? 'copied' : 'moved'}.`)
    if (items.some((p) => isWithin(dest, p))) return void toast.error(`A folder can’t be ${copy ? 'copied' : 'moved'} into itself.`)
    const asJob = copy || items.some((p) => driveOf(p) !== driveOf(dest))
    let existing: Entry[]
    try {
      existing = await entriesOf(dest)
    } catch (err) {
      return void toast.error(errorMessage(err))
    }
    const kinds = new Map(existing.map((e) => [e.name, e.isDir]))
    const isDir = (p: string) =>
      queryClient.getQueryData<Entry[]>(['list', parentOf(p)])?.find((e) => e.path === p)?.isDir ?? false
    // Copying into the item's own folder always makes a "name (1)" copy.
    const self = (p: string) => parentOf(p) === dest
    const clash = items.filter((p) => kinds.has(baseName(p)) && !self(p))

    const go = async (res: Resolution) => {
      const all = new Set([...kinds.keys(), ...items.map(baseName)])
      const pairs: { from: string; to: string; replace?: boolean }[] = []
      for (const p of items) {
        let name = baseName(p)
        let replace = false
        if (kinds.has(name)) {
          if (res === 'skip' && !self(p)) continue
          // Only like replaces like: a file a file, a folder (merged) a folder.
          // A same-drive rename can't merge folders, so those keep both.
          const same = isDir(p) === kinds.get(name) && (asJob || !isDir(p))
          if (res === 'replace' && same && !self(p)) replace = true
          else {
            name = uniqueName(name, all)
            all.add(name)
          }
        }
        pairs.push({ from: p, to: joinPath(dest, name), ...(replace ? { replace } : {}) })
      }
      if (!pairs.length) return
      if (asJob) {
        await startTransfer({ move: !copy, items: pairs })
        return
      }
      const done = await moveAll(pairs)
      if (!done.length) return
      const where = baseName(dest)
      toast.success(done.length === 1 ? `Moved “${baseName(done[0].from)}” to ${where}` : `Moved ${plural(done.length, 'item')} to ${where}`, {
        action: {
          label: 'Undo',
          onClick: () => void moveAll(done.map(({ from, to }) => ({ from: to, to: from })).reverse()),
        },
      })
    }
    if (!clash.length) return go('keepBoth')
    const verb = copy ? 'Copy' : 'Move'
    open({
      kind: 'conflict',
      title: clash.length === 1 ? `“${baseName(clash[0])}” already exists in ${baseName(dest)}` : `${clash.length} names already exist in ${baseName(dest)}`,
      names: clash.map(baseName),
      confirmLabel: verb,
      choices: [
        { value: 'keepBoth', label: 'Keep both', hint: `${verb} as “${uniqueName(baseName(clash[0]), new Set(kinds.keys()))}”` },
        {
          value: 'replace',
          label: 'Replace',
          hint: asJob ? 'Files overwrite same-named files; folders are merged' : 'Files overwrite same-named files; folders are kept as both',
        },
        { value: 'skip', label: 'Skip', hint: `${verb} only the rest` },
      ],
      onChoose: (v) => void go(v as Resolution),
    })
  }
}

/** Downloads one file directly, or several items (and folders) as one zip. */
export async function download(items: { path: string; isDir: boolean }[]) {
  if (!items.length) return
  try {
    const { url } =
      items.length === 1 && !items[0].isDir
        ? unwrap(await api.POST('/v1/fs/link', { body: { path: items[0].path, download: true } }))
        : unwrap(await api.POST('/v1/fs/zip', { body: { paths: items.map((i) => i.path) } }))
    const a = document.createElement('a')
    a.href = url
    a.rel = 'noopener'
    document.body.append(a)
    a.click()
    a.remove()
  } catch (err) {
    toast.error(`Couldn’t start the download: ${errorMessage(err)}`)
  }
  void queryClient.invalidateQueries({ queryKey: ['recent'] })
}
