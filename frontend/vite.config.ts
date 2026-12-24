import { svelte } from '@sveltejs/vite-plugin-svelte'
import { svelteTesting } from '@testing-library/svelte/vite'
import { defineConfig } from 'vitest/config'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const frontendRoot = fileURLToPath(new URL('.', import.meta.url))

export default defineConfig({
  plugins: [svelte(), svelteTesting()],
  base: './',
  build: {
    outDir: '../internal/desktop/web',
    emptyOutDir: true,
    rollupOptions: {
      input: {
        main: resolve(frontendRoot, 'index.html'),
        computerUseIndicator: resolve(frontendRoot, 'computer-use-indicator.html'),
      },
    },
  },
  test: { environment: 'jsdom' },
})
