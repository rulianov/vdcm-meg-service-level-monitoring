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
  // No hot reload (a sweep must not reload mid-run) and no console forwarding: Vite 8 crashes on the stack trace of an error
  // forwarded from Firefox or WebKit (removeTimestampQuery of null). Page errors are read in the browser instead.
  server: { port: 5198, strictPort: true, host: '127.0.0.1', hmr: false, forwardConsole: false, fs: { allow: ['..'] } },
  cacheDir: fileURLToPath(new URL('../node_modules/.vite-responsive-harness', import.meta.url)),
})
