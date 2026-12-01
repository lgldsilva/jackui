import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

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
    proxy: {
      '/api': 'http://localhost:8989',
      // /status is a root endpoint (build metadata), not under /api.
      '/status': 'http://localhost:8989',
      // Readiness probe fetched by client.ts getHealth() — without the proxy
      // the dev-server SPA fallback answers with HTML and the JSON parse throws.
      '/healthz': 'http://localhost:8989'
    }
  }
})
