import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type Entry } from '../api/client'
import { setCut } from './clipboard'
import { useOpenDialog } from './dialogs'
import { useFavoritePaths } from './shortcuts'
import { downloadAll } from './transfer'
import { useTrashMany } from './trash'

/** What can be done to several selected items at once. */
export function useBulkActions(items: Entry[]) {
  const open = useOpenDialog()
  const trash = useTrashMany()
  const qc = useQueryClient()
  const starred = useFavoritePaths()
  const paths = items.map((e) => e.path)
  const files = items.filter((e) => !e.isDir)
  const allStarred = items.length > 0 && items.every((e) => starred.has(e.path))
  return {
    count: items.length,
    fileCount: files.length,
    allStarred,
    download: () => {
      if (files.length < items.length) toast.info('Folders are skipped; downloading folders comes with zip downloads.')
      void downloadAll(files.map((e) => e.path))
    },
    moveTo: () => open({ kind: 'moveTo', paths }),
    cut: () => {
      setCut(paths)
      toast(`Cut ${items.length === 1 ? `“${items[0].name}”` : `${items.length} items`}`, {
        description: 'Open another folder and press Ctrl+V (or use Paste) to move them there.',
      })
    },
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
