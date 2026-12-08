import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  root: fileURLToPath(new URL('.', import.meta.url)),
  base: './',
  plugins: [svelte()],
  server: {
    proxy: {
      '/api': { target: 'http://localhost:8080', configure: proxy => {
        proxy.on('proxyReq', (request, incoming) => {
          if (incoming.headers.origin === 'http://' + incoming.headers.host)
            request.setHeader('Origin', 'http://localhost:8080');
        });
      }},
      '/ws': { target: 'ws://localhost:8080', ws: true, rewriteWsOrigin: true }
    }
  }
});
