import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import { bootstrapTheme } from './lib/theme'
import { bootstrapTvMode } from './lib/tv/tvMode'
import { bootRouteRestore } from './lib/bootRoute'
import { listenDeepLinks } from './lib/incomingQueue'
import { registerServiceWorker } from './lib/push'
import { installUnhandledRejectionToast } from './lib/unhandledRejection'
import { notify } from './components/Toast'
import ErrorBoundary from './components/ErrorBoundary'
import i18n, { i18nReady } from './lib/i18n'
import { getSafeSessionStorage, installChunkReloadGuard } from './lib/chunkReload'
import './index.css'

installChunkReloadGuard({ reload: () => window.location.reload(), storage: getSafeSessionStorage(),
  addEventListener: window.addEventListener.bind(window), removeEventListener: window.removeEventListener.bind(window) })

// Set the dark class + color-scheme BEFORE React renders so the first paint
// already matches the user's stored choice (avoids a flash of the wrong theme).
bootstrapTheme()

// TV mode (remote / D-pad): ?tv=1|0, the stored Settings choice, or a TV browser.
bootstrapTvMode()

// Clean legacy entries before the authenticated PWA route restorer reads them.
bootRouteRestore()

// Push-only service worker (no fetch handler — see web/public/sw.js). Needed
// so Web Push arrives with the tab closed; iOS additionally requires the PWA
// installed to the home screen.
registerServiceWorker()

// Last-resort feedback for rejections no handler caught (see the module doc).
installUnhandledRejectionToast((msg) => notify(msg, 'error'))

void i18nReady.finally(() => {
  listenDeepLinks()
  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <BrowserRouter>
        <ErrorBoundary title={i18n.t('common.errorTitle')}>
          <App />
        </ErrorBoundary>
      </BrowserRouter>
    </React.StrictMode>,
  )
})
