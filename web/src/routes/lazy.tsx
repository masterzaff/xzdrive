import { lazy, Suspense, type ReactNode } from 'react'
import { Spinner } from '../lib/ui'

// The file browser is the landing page, so it ships in the main bundle; the
// other pages load when first visited.
export const GoogleCallbackPage = lazy(() => import('./oauth').then((m) => ({ default: m.GoogleCallbackPage })))
export const RecentPage = lazy(() => import('./recent').then((m) => ({ default: m.RecentPage })))
export const SearchPage = lazy(() => import('./search').then((m) => ({ default: m.SearchPage })))
export const SettingsPage = lazy(() => import('./settings').then((m) => ({ default: m.SettingsPage })))
export const TrashPage = lazy(() => import('./trash').then((m) => ({ default: m.TrashPage })))

export function Page({ children }: { children: ReactNode }) {
  return (
    <Suspense
      fallback={
        <div className="flex justify-center p-16 text-muted">
          <Spinner className="size-6" />
        </div>
      }
    >
      {children}
    </Suspense>
  )
}

