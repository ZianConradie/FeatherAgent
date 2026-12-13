import { svelte } from '@sveltejs/vite-plugin-svelte'
import { svelteTesting } from '@testing-library/svelte/vite'
import { defineConfig } from 'vitest/config'
export default defineConfig({plugins:[svelte(),svelteTesting()],base:'./',build:{outDir:'../internal/desktop/web',emptyOutDir:true},test:{environment:'jsdom'}})
