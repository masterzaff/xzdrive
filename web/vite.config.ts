import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// Libraries go in their own chunks so an app update doesn't make browsers
// re-download them; pages other than the file browser load on demand
// (see router.tsx).
const vendor: [name: string, test: RegExp][] = [
  ['react', /node_modules[\\/](react|react-dom|scheduler)[\\/]/],
  ['tanstack', /node_modules[\\/]@tanstack[\\/]/],
  ['radix', /node_modules[\\/](@radix-ui|radix-ui)[\\/]/],
  ['vendor', /node_modules[\\/]/],
]

// https://vite.dev/config/
export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: vendor.map(([name, test], i) => ({ name, test, priority: vendor.length - i })),
        },
      },
    },
  },
})
