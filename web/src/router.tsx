import { createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { FilesPage } from './routes/files'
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

const routeTree = rootRoute.addChildren([indexRoute, filesRoute])

export const router = createRouter({ routeTree })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
