import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'
import { captureGitHubCallback } from './lib/githubCallback.ts'
import { cssVars } from './lib/theme.ts'

// Before the router reads the address: GitHub's code must not stay in it.
captureGitHubCallback()

for (const [name, value] of Object.entries(cssVars())) document.documentElement.style.setProperty(name, value)

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
