import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import type { Plugin } from 'vite'
import { defineConfig } from 'vitest/config'
import { findViolations } from './scripts/check-csp.mjs'
import { BRAND_NAME } from './src/brand/name.ts'

// The platform serves this app under script-src 'self' (Docs/phase-6-spec.md, decision 1). A build whose page holds an inline script or an inline event
// handler would not run there, so the build itself fails on one: the same function as scripts/check-csp.mjs (which CI runs on dist/ as well).
function cspGuard(): Plugin {
  let page = ''
  return {
    name: 'csp-guard',
    apply: 'build',
    configResolved(config) {
      page = resolve(config.root, config.build.outDir, 'index.html')
    },
    closeBundle() {
      const found = findViolations(readFileSync(page, 'utf8'))
      if (found.length > 0) {
        throw new Error(`the built page holds what the Content-Security-Policy refuses: ${found.join('; ')}`)
      }
    },
  }
}

// The static <title> of index.html (what the tab says before the app has started) takes the product name from the brand file at build time, so the name is written in no other
// file (scripts/check-brand.sh). The page holds the placeholder %BRAND_NAME%.
function brandTitle(): Plugin {
  return {
    name: 'brand-title',
    transformIndexHtml: { order: 'pre', handler: (html) => html.replaceAll('%BRAND_NAME%', BRAND_NAME) },
  }
}

export default defineConfig({
  plugins: [react(), tailwindcss(), brandTitle(), cspGuard()],
  build: {
    // The polyfill for <link rel=modulepreload> is a script injected into the entry: the supported browsers need none.
    modulePreload: { polyfill: false },
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test-setup.ts'],
    // the app's own tests, and the unit tests of the helpers the browser specs use (e2e/support/*.test.ts, e.g. the TOTP vectors): never the specs themselves (`*.spec.ts` is Playwright's)
    include: ['src/**/*.test.{ts,tsx}', 'e2e/support/**/*.test.ts'],
  },
})
