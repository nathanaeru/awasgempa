import vue from '@vitejs/plugin-vue'
import { defineConfig, loadEnv } from 'vite'

// Saat `npm run dev`, semua request ke /api diteruskan ke backend Go.
// Ini membuat frontend dan API terlihat "satu origin" (sama seperti nginx di Docker),
// jadi tidak perlu mengatur CORS di backend.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '')
  const target = env.VITE_API_PROXY || 'http://localhost:8000'
  return {
    plugins: [vue()],
    server: {
      host: true,
      port: 5173,
      proxy: { '/api': target, '/health': target, '/ready': target },
    },
  }
})
