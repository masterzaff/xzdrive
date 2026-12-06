/** "a.txt" → "a (1).txt", the first free name (same rule as the server). */
export function uniqueName(name: string, taken: Set<string>): string {
  if (!taken.has(name)) return name
  const dot = name.lastIndexOf('.')
  const [base, ext] = dot > 0 ? [name.slice(0, dot), name.slice(dot)] : [name, '']
  for (let n = 1; ; n++) {
    const c = `${base} (${n})${ext}`
    if (!taken.has(c)) return c
  }
}

export const joinPath = (dir: string, name: string) => (dir === '/' ? '' : dir) + '/' + name

/** The drive a virtual path is on: "/drive1/a/b" → "drive1". */
export const driveOf = (p: string) => p.split('/')[1] ?? ''

/** True when p is dir or inside it. */
export const isWithin = (p: string, dir: string) => p === dir || p.startsWith(dir + '/')
