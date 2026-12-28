import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The build goes where the Go binary embeds it. In development, run Conveyarr
// next to `npm run dev`: requests to the API are forwarded to it.
export default defineConfig({
  base: './',
  plugins: [react(), tailwindcss()],
  build: { outDir: '../internal/server/dist', emptyOutDir: true },
  server: { proxy: { '/api': process.env.CONVEYARR_URL ?? 'http://127.0.0.1:8585' } },
})
