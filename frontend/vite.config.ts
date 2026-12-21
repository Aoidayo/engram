import { defineConfig } from 'vitest/config';
import { fileURLToPath } from 'node:url';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import tailwindcss from '@tailwindcss/vite';

/**
 * Vite build and test configuration
 * Configures the pure client-side SPA build and the Vitest test suite.
 */
export default defineConfig({
  plugins: [
    tailwindcss(),
    svelte(),
    {
      name: 'editor-asset-hints',
      transformIndexHtml(_html, { bundle, path }) {
        if (!bundle || path !== '/index.html') return;
        const files = new Set<string>();
        function collect(file: string) {
          const chunk = bundle?.[file];
          if (!chunk || chunk.type !== 'chunk' || files.has(file)) return;
          files.add(file);
          chunk.viteMetadata?.importedCss.forEach(css => files.add(css));
          chunk.imports.forEach(collect);
        }
        for (const chunk of Object.values(bundle)) {
          if (chunk.type === 'chunk' && (chunk.name === 'editFrame' || chunk.facadeModuleId?.endsWith('/editframe/blocks.ts'))) {
            collect(chunk.fileName);
          }
        }
        return [{ tag: 'meta', attrs: { name: 'editor-assets', content: [...files].join(' ') } }];
      },
    },
  ],
  server: {
    port: 5173,
    strictPort: true,
  },
  build: {
    target: 'es2022',
    // No external runtime dependencies; the output is fully self-contained
    assetsInlineLimit: 4096,
    rollupOptions: {
      // Three independent entries: the SPA shell (index.html), the card frame document
      // (card-frame.html) and the rich-text editing frame (edit-frame.html). They must be listed
      // explicitly because Vite otherwise builds index.html alone; the SPA output keeps its
      // index.html name so the Go shell keeps serving the same entry.
      input: {
        main: fileURLToPath(new URL('./index.html', import.meta.url)),
        cardFrame: fileURLToPath(new URL('./card-frame.html', import.meta.url)),
        editFrame: fileURLToPath(new URL('./edit-frame.html', import.meta.url)),
      },
    },
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
});
