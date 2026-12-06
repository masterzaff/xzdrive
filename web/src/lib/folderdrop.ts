// Turning dropped or picked folders into files with relative paths.

export interface PickedFile {
  file: File
  /** Folder path inside what was picked, e.g. "Trip/day 1" ("" for top-level files). */
  rel: string
}

const dirOf = (p: string) => p.slice(0, Math.max(0, p.lastIndexOf('/')))

/** macOS/Windows housekeeping files, left out of folder uploads. */
export const isJunk = (name: string) => name.startsWith('._') || name === '.DS_Store' || /^(thumbs\.db|desktop\.ini)$/i.test(name)
// Files picked one by one are uploaded whatever their name; only files that
// come along inside a folder are filtered.
const keep = (p: PickedFile) => !p.rel || !isJunk(p.file.name)

/** Files from <input webkitdirectory>, which carry webkitRelativePath. */
export function fromDirectoryInput(files: FileList | File[]): PickedFile[] {
  return Array.from(files)
    .map((file) => ({ file, rel: dirOf(file.webkitRelativePath || file.name) }))
    .filter(keep)
}

function readAll(reader: FileSystemDirectoryReader): Promise<FileSystemEntry[]> {
  // readEntries returns batches (about 100 in Chrome) until an empty one.
  return new Promise((resolve, reject) => {
    const out: FileSystemEntry[] = []
    const next = () =>
      reader.readEntries((batch) => {
        if (!batch.length) return resolve(out)
        out.push(...batch)
        next()
      }, reject)
    next()
  })
}

const fileOf = (e: FileSystemFileEntry) => new Promise<File>((resolve, reject) => e.file(resolve, reject))

async function walk(entry: FileSystemEntry, rel: string, out: PickedFile[]) {
  if (entry.isFile) {
    out.push({ file: await fileOf(entry as FileSystemFileEntry), rel })
  } else if (entry.isDirectory) {
    const sub = rel ? `${rel}/${entry.name}` : entry.name
    for (const child of await readAll((entry as FileSystemDirectoryEntry).createReader())) await walk(child, sub, out)
  }
}

/** Files (and folders, recursively) dropped from the desktop. */
export async function fromDrop(dt: DataTransfer): Promise<PickedFile[]> {
  // Entries must be taken synchronously, before the first await.
  const entries = Array.from(dt.items)
    .filter((i) => i.kind === 'file')
    .map((i) => i.webkitGetAsEntry?.() ?? null)
  const plain = Array.from(dt.files)
  const out: PickedFile[] = []
  if (entries.some((e) => !e)) return plain.map((file) => ({ file, rel: '' })) // no entry API
  for (const e of entries) await walk(e!, '', out)
  return out.filter(keep)
}

/** Top-level names a pick would create in the target folder. */
export function topNames(items: PickedFile[]): { name: string; isDir: boolean }[] {
  const seen = new Map<string, boolean>()
  for (const { file, rel } of items) {
    const top = rel ? rel.split('/')[0] : file.name
    seen.set(top, seen.get(top) || !!rel)
  }
  return [...seen].map(([name, isDir]) => ({ name, isDir }))
}
