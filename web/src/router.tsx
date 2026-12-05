import { Outlet, createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { FilesPage } from './routes/files'

const rootRoute = createRootRoute({
  component: () => (
    <div className="min-h-dvh bg-white text-neutral-900 dark:bg-neutral-950 dark:text-neutral-100">
      <header className="border-b border-neutral-200 px-4 py-3 font-semibold dark:border-neutral-800">xzdrive</header>
      <Outlet />
    </div>
  ),
})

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
