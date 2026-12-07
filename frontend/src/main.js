import '@fontsource-variable/archivo/wdth.css'
import '@fontsource-variable/jetbrains-mono'
import './style.css'
import { createApp } from 'vue'
import App from './App.vue'

createApp(App).mount('#app')

// Service worker: notifikasi sistem + persiapan Web Push. Hanya di HTTPS atau localhost.
if ('serviceWorker' in navigator && (location.protocol === 'https:' || location.hostname === 'localhost')) {
  window.addEventListener('load', () => navigator.serviceWorker.register('/sw.js').catch(() => {}))
}
