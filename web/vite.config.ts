// Development: npm run dev (port 5173, /api proxied to the Go backend on 8090)
// Build: npm run build -> ../cmd/server/web/dist, packaged into the binary by Go with go:embed
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [tailwindcss(), react()],
  server: {
    port: 5173,
    proxy: { '/api': { target: process.env.CS_BACKEND_URL ?? 'http://127.0.0.1:8090', changeOrigin: true } },
  },
  build: { outDir: '../cmd/server/web/dist', emptyOutDir: true, sourcemap: false },
});
