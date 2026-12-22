import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const backend = 'http://localhost:8989'

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: '../ui/dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks: {
          // Isolate hls.js so it lands in its own long-cache chunk, loaded only
          // when MSE HLS is actually attached — not in the initial/player bundle.
          hls: ['hls.js'],
          // Framework & utility vendor splits for stable long-term caching.
          'react-vendor': ['react', 'react-dom', 'react-router-dom'],
          vendor: ['axios', 'i18next', 'react-i18next'],
        },
      },
    },
  },
  server: {
    // changeOrigin stays off (the string shorthand turns it on): the backend
    // must see the dev server's own Host to recognize the page's origin.
    proxy: {
      '/api': { target: backend, changeOrigin: false },
      // /status is a root endpoint (build metadata), not under /api.
      '/status': { target: backend, changeOrigin: false },
      // Readiness probe fetched by client.ts getHealth() — without the proxy
      // the dev-server SPA fallback answers with HTML and the JSON parse throws.
      '/healthz': { target: backend, changeOrigin: false }
    }
  }
})
