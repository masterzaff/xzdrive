import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap, type components } from '../api/client'

export type Favorite = components['schemas']['Favorite']
export type RecentFile = components['schemas']['RecentFile']

export function useFavorites() {
  return useQuery({ queryKey: ['favorites'], queryFn: async () => unwrap(await api.GET('/v1/favorites')) })
}

/** Paths that are starred, for menus that offer star/unstar. */
export function useFavoritePaths() {
  const favs = useFavorites()
  return useMemo(() => new Set(favs.data?.map((f) => f.path)), [favs.data])
}

export function useToggleFavorite() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (v: { path: string; on: boolean }) => {
      if (v.on) unwrap(await api.POST('/v1/favorites', { body: { path: v.path } }))
      else unwrap(await api.DELETE('/v1/favorites', { params: { query: { path: v.path } } }))
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['favorites'] }),
    onError: (err) => toast.error(errorMessage(err)),
  })
}

export function useRecent() {
  return useQuery({ queryKey: ['recent'], queryFn: async () => unwrap(await api.GET('/v1/recent')) })
}

export function useClearRecent() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(await api.DELETE('/v1/recent')),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['recent'] }),
    onError: (err) => toast.error(errorMessage(err)),
  })
}
