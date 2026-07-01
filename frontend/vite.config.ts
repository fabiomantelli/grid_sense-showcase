import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// When Vite runs inside Docker (docker-compose.dev.yml) the API is reachable
// via the service name "api", not "localhost". Set VITE_API_TARGET in the
// compose file to override. Falls back to localhost for running Vite on the host.
const apiHttp = process.env.VITE_API_TARGET ?? 'http://localhost:8080'
const apiWs   = apiHttp.replace(/^http/, 'ws')

export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      '/api': apiHttp,
      '/ws':  { target: apiWs, ws: true },
    },
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
})
