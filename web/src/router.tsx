import { createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { FilesPage } from './routes/files'
import { GoogleCallbackPage } from './routes/oauth'
import { SearchPage } from './routes/search'
import { TrashPage } from './routes/trash'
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
    return <GoogleCallbackPage {...googleCallbackRoute.useSearch()} />
  },
})

const trashRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'trash',
  component: TrashPage,
})

const searchRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: 'search',
  validateSearch: (s: Record<string, unknown>) => ({ q: str(s.q) ?? '' }),
  component: function SearchRouteView() {
    return <SearchPage q={searchRoute.useSearch().q} />
  },
})

const routeTree = rootRoute.addChildren([indexRoute, filesRoute, trashRoute, searchRoute, googleCallbackRoute])

export const router = createRouter({ routeTree })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
