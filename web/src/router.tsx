import { createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { FilesPage } from './routes/files'
import { GoogleCallbackPage, Page, RecentPage, SearchPage, SettingsPage, TrashPage } from './routes/lazy'
import { Shell } from './shell'

const rootRoute = createRootRoute({ component: Shell })

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/files/$', params: { _splat: '' } })
  },
})

// /files/drive1/photos → virtual path "/drive1/photos"
const filesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'files/$',
  component: function Files() {
    const { _splat } = filesRoute.useParams()
    return <FilesPage path={'/' + (_splat ?? '')} />
  },
})

const str = (v: unknown) => (typeof v === 'string' ? v : undefined)

const googleCallbackRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'oauth/google',
  validateSearch: (s: Record<string, unknown>) => ({ state: str(s.state), code: str(s.code), error: str(s.error) }),
  component: function GoogleCallback() {
    return (
      <Page>
        <GoogleCallbackPage {...googleCallbackRoute.useSearch()} />
      </Page>
    )
  },
})

const trashRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'trash',
  component: () => (
    <Page>
      <TrashPage />
    </Page>
  ),
})

const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'settings',
  component: () => (
    <Page>
      <SettingsPage />
    </Page>
  ),
})

const recentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'recent',
  component: () => (
    <Page>
      <RecentPage />
    </Page>
  ),
})

const searchRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'search',
  validateSearch: (s: Record<string, unknown>) => ({ q: str(s.q) ?? '' }),
  component: function SearchRouteView() {
    return (
      <Page>
        <SearchPage q={searchRoute.useSearch().q} />
      </Page>
    )
  },
})

const routeTree = rootRoute.addChildren([indexRoute, filesRoute, recentRoute, trashRoute, searchRoute, settingsRoute, googleCallbackRoute])

export const router = createRouter({ routeTree })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
