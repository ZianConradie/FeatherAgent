import { svelte } from '@sveltejs/vite-plugin-svelte'
import { defineConfig } from 'vitest/config'
export default defineConfig({plugins:[svelte()],base:'./',build:{outDir:'../internal/desktop/web',emptyOutDir:true},test:{environment:'jsdom'}})
