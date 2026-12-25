import { beforeEach, describe, expect, it, vi } from 'vitest'

const { emergencyStop } = vi.hoisted(() => ({ emergencyStop: vi.fn() }))
vi.mock('../bindings/github.com/featheragent/featheragent/internal/desktop/backend', () => ({
  EmergencyStopComputerUse: emergencyStop,
}))

describe('Computer Use stop indicator', () => {
  beforeEach(() => {
    vi.resetModules()
    document.body.innerHTML = '<div id="indicator-root"></div>'
    window.history.replaceState({}, '', '/computer-use-indicator.html?mode=stop')
    emergencyStop.mockReset()
  })

  it('keeps the status concise and exposes the Stop action', async () => {
    await import('./computer-use-indicator')
    expect(document.querySelector('.computer-use-stop-status')?.textContent).toBe('FeatherAgent active')
    expect(document.querySelector('button')?.textContent).toBe('Stop')
    expect(document.querySelector('button')?.getAttribute('aria-label')).toBe('Emergency stop Computer Use')
  })
})
