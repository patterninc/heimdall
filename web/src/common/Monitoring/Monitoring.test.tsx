import { render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

const datadogRum = vi.hoisted(() => ({ init: vi.fn(), addError: vi.fn() }))
vi.mock('@datadog/browser-rum', () => ({ datadogRum }))
vi.mock('next/server', () => ({ connection: vi.fn(async () => {}) }))

const credentials = {
  HEIMDALL_DD_RUM_APPLICATION_ID: 'app-id',
  HEIMDALL_DD_RUM_CLIENT_TOKEN: 'pub-token',
}

const renderMonitoring = async () => {
  vi.resetModules()
  const { default: Monitoring } = await import('./Monitoring')
  const { connection } = await import('next/server')
  const element = await Monitoring()
  render(<>{element}</>)
  return { element, connection }
}

describe('Monitoring', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
    datadogRum.init.mockReset()
  })

  it('renders nothing and never loads the SDK when the variables are unset', async () => {
    vi.stubEnv('HEIMDALL_DD_RUM_APPLICATION_ID', '')
    vi.stubEnv('HEIMDALL_DD_RUM_CLIENT_TOKEN', '')

    const { element, connection } = await renderMonitoring()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(connection).toHaveBeenCalled()
    expect(element).toBeNull()
    expect(datadogRum.init).not.toHaveBeenCalled()
  })

  it('reads the variables at request time and starts RUM in the browser', async () => {
    Object.entries(credentials).forEach(([key, value]) =>
      vi.stubEnv(key, value),
    )

    const { element } = await renderMonitoring()

    expect(element).not.toBeNull()
    await vi.waitFor(() => expect(datadogRum.init).toHaveBeenCalledTimes(1))
    expect(datadogRum.init).toHaveBeenCalledWith(
      expect.objectContaining({
        applicationId: 'app-id',
        clientToken: 'pub-token',
        sessionReplaySampleRate: 0,
        defaultPrivacyLevel: 'mask',
      }),
    )
  })
})
