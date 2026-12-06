import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { setClip } from './clipboard'
import { useOpenDialog } from './dialogs'
import { useStatus } from './hooks'
import { useFavoritePaths } from './shortcuts'
import { downloadAll } from './transfer'
import { useTrashMany } from './trash'

/** What can be done to several selected items at once. */
export function useBulkActions(items: Entry[]) {
  const open = useOpenDialog()
  const locked = useStatus().data?.encryption !== 'unlocked'
  const trash = useTrashMany()
  const qc = useQueryClient()
  const starred = useFavoritePaths()
  const paths = items.map((e) => e.path)
  const files = items.filter((e) => !e.isDir)
  const allStarred = items.length > 0 && items.every((e) => starred.has(e.path))
  const clip = (mode: 'cut' | 'copy') => {
    setClip(paths, mode)
    const what = items.length === 1 ? `“${items[0].name}”` : `${items.length} items`
    toast(`${mode === 'cut' ? 'Cut' : 'Copied'} ${what}`, {
      description: `Open a folder and press Ctrl+V (or use Paste) to ${mode === 'cut' ? 'move them there' : 'put copies there'}.`,
    })
  }
  return {
    count: items.length,
    fileCount: files.length,
    allStarred,
    locked,
    download: () => {
      if (files.length < items.length) toast.info('Folders are skipped; downloading folders comes with zip downloads.')
      void downloadAll(files.map((e) => e.path))
    },
    moveTo: () => open({ kind: 'moveTo', paths }),
    copyTo: () => open({ kind: 'moveTo', paths, copy: true }),
    convert: () => open({ kind: 'convertMany', items }),
    cut: () => clip('cut'),
    copy: () => clip('copy'),
    star: async () => {
      try {
        for (const p of paths) {
          if (allStarred) unwrap(await api.DELETE('/v1/favorites', { params: { query: { path: p } } }))
          else if (!starred.has(p)) unwrap(await api.POST('/v1/favorites', { body: { path: p } }))
        }
      } catch (err) {
        toast.error(errorMessage(err))
      }
      await qc.invalidateQueries({ queryKey: ['favorites'] })
    },
    trash: () => trash.mutate(paths),
  }
}
