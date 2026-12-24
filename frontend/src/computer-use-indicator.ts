import { EmergencyStopComputerUse } from '../bindings/github.com/featheragent/featheragent/internal/desktop/backend'
import './computer-use-indicator.css'

declare global {
  interface Window {
    __featherComputerUseSession?: (session: string) => void
    __featherComputerUseUpdate?: (action: string, x: number, y: number, click: boolean, visible: boolean) => void
  }
}

const root = document.getElementById('indicator-root')!
const mode = new URLSearchParams(window.location.search).get('mode')

if (mode === 'stop') {
  let activeSession = ''
  window.__featherComputerUseSession = session => { activeSession = session }
  document.body.className = 'computer-use-stop-page'
  const pill = document.createElement('div')
  pill.className = 'computer-use-stop-pill'
  const status = document.createElement('span')
  status.className = 'computer-use-stop-status'
  status.textContent = 'FeatherAgent is controlling this screen'
  const button = document.createElement('button')
  button.type = 'button'
  button.textContent = 'Stop'
  button.setAttribute('aria-label', 'Emergency stop Computer Use')
  button.addEventListener('click', async () => {
    button.disabled = true
    button.textContent = 'Stopping…'
    try {
      await EmergencyStopComputerUse(activeSession)
    } catch {
      button.disabled = false
      button.textContent = 'Stop'
    }
  })
  pill.append(status, button)
  root.append(pill)
} else {
  document.body.className = 'computer-use-overlay-page'
  const tint = document.createElement('div')
  tint.className = 'computer-use-screen-tint'
  const cursor = document.createElement('div')
  cursor.className = 'computer-use-cursor'
  cursor.setAttribute('aria-hidden', 'true')
  const pulse = document.createElement('div')
  pulse.className = 'computer-use-click-pulse'
  pulse.setAttribute('aria-hidden', 'true')
  root.append(tint, cursor, pulse)

  window.__featherComputerUseUpdate = (action, x, y, click, visible) => {
    cursor.style.display = visible ? 'block' : 'none'
    if (visible) {
      cursor.style.left = `${x}px`
      cursor.style.top = `${y}px`
    }
    if (click && visible) {
      pulse.style.display = 'block'
      pulse.style.left = `${x - 18}px`
      pulse.style.top = `${y - 18}px`
      pulse.classList.remove('animate')
      void pulse.offsetWidth
      pulse.classList.add('animate')
    }
    root.dataset.action = action
  }
}
