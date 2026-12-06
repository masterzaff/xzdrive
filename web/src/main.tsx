import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@fontsource-variable/geist'
import '@fontsource-variable/geist-mono'
import './index.css'
import { queryClient } from './lib/queryClient'
import { router } from './router'

// No browser context menu: the app has its own on files and folders. Text
// fields keep theirs (paste, spelling), as does anything marked
// data-native-menu.
document.addEventListener('contextmenu', (ev) => {
  const t = ev.target as Element | null
  if (!t?.closest('input, textarea, [contenteditable="true"], [data-native-menu]')) ev.preventDefault()
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
)
