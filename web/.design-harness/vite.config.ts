import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const here = fileURLToPath(new URL('.', import.meta.url))
export default defineConfig({
  root: here,
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('../src', import.meta.url)),
      'node:fs': fileURLToPath(new URL('./nodeshim.ts', import.meta.url)),
      'node:path': fileURLToPath(new URL('./nodeshim.ts', import.meta.url)),
      'node:url': fileURLToPath(new URL('./nodeshim.ts', import.meta.url)),
    },
  },
  server: { port: 5199, strictPort: true, fs: { allow: ['..'] } },
  cacheDir: fileURLToPath(new URL('../node_modules/.vite-design-harness', import.meta.url)),
})
