/** Saves the recovery kit as a text file with a short explanation. */
export function saveKitFile(kit: string) {
  const text = [
    'xzdrive recovery kit',
    `Created: ${new Date().toISOString()}`,
    '',
    'With your encryption passphrase, this restores access to your encrypted',
    'files on a new server. Without both, encrypted files are lost for good.',
    'Keep it somewhere other than the xzdrive server.',
    '',
    kit,
    '',
  ].join('\n')
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
  const a = document.createElement('a')
  a.href = url
  a.download = 'xzdrive-recovery-kit.txt'
  a.click()
  URL.revokeObjectURL(url)
}
