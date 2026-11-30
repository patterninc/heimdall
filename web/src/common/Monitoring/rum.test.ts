import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { RumConfig } from './config'

const datadogRum = vi.hoisted(() => ({ init: vi.fn(), addError: vi.fn() }))
vi.mock('@datadog/browser-rum', () => ({ datadogRum }))

const config: RumConfig = {
  applicationId: 'app-id',
  clientToken: 'pub-token',
  site: 'datadoghq.eu',
  service: 'heimdall-web',
  env: 'prod',
  version: '1.2.3',
  sessionSampleRate: 50,
  sessionReplaySampleRate: 0,
  defaultPrivacyLevel: 'mask',
}

const loadRum = () => import('./rum')

describe('rum', () => {
  beforeEach(() => {
    vi.resetModules()
    datadogRum.init.mockReset()
    datadogRum.addError.mockReset()
  })

  it('does not load the SDK or report errors while RUM is not started', async () => {
    const { reportError } = await loadRum()

    expect(reportError(new Error('boom'))).toBeUndefined()
    expect(datadogRum.init).not.toHaveBeenCalled()
    expect(datadogRum.addError).not.toHaveBeenCalled()
  })

  it('sends errors caught before start once RUM starts, up to a limit', async () => {
    const { reportError, startRum } = await loadRum()
    const early = new Error('early')
    reportError(early)
    for (let i = 0; i < 20; i++) reportError(new Error(`more ${i}`))

    await startRum(config)
    await startRum(config)

    expect(datadogRum.addError).toHaveBeenCalledTimes(10)
    expect(datadogRum.addError).toHaveBeenNthCalledWith(1, early, {
      source: 'nextjs-error-boundary',
    })
  })

  it('starts the SDK once with the config and private defaults', async () => {
    const { startRum } = await loadRum()

    await Promise.all([startRum(config), startRum(config)])

    expect(datadogRum.init).toHaveBeenCalledTimes(1)
    expect(datadogRum.init).toHaveBeenCalledWith({
      applicationId: 'app-id',
      clientToken: 'pub-token',
      site: 'datadoghq.eu',
      service: 'heimdall-web',
      env: 'prod',
      version: '1.2.3',
      sessionSampleRate: 50,
      sessionReplaySampleRate: 0,
      defaultPrivacyLevel: 'mask',
      enablePrivacyForActionName: true,
      trackUserInteractions: true,
      trackResources: true,
      trackLongTasks: true,
      beforeSend: expect.any(Function),
    })
  })

  it('removes query strings from view, referrer and resource URLs', async () => {
    const { startRum } = await loadRum()
    await startRum(config)
    const [{ beforeSend }] = datadogRum.init.mock.calls[0]
    const event = {
      type: 'resource',
      view: {
        url: 'https://heimdall.test/jobs?user=alice&status=FAILED',
        referrer: 'https://heimdall.test/commands?name=secret',
      },
      resource: { url: 'https://heimdall.test/api/v1/jobs?user=alice' },
    }

    expect(beforeSend(event)).toBe(true)
    expect(event).toEqual({
      type: 'resource',
      view: {
        url: 'https://heimdall.test/jobs',
        referrer: 'https://heimdall.test/commands',
      },
      resource: { url: 'https://heimdall.test/api/v1/jobs' },
    })
  })

  it('keeps an empty referrer and leaves other event types without a resource', async () => {
    const { startRum } = await loadRum()
    await startRum(config)
    const [{ beforeSend }] = datadogRum.init.mock.calls[0]
    const event = {
      type: 'view',
      view: { url: 'https://heimdall.test/clusters?id=c1', referrer: '' },
    }

    expect(beforeSend(event)).toBe(true)
    expect(event).toEqual({
      type: 'view',
      view: { url: 'https://heimdall.test/clusters', referrer: '' },
    })
  })

  it('reports boundary errors with the Next.js digest after start', async () => {
    const { reportError, startRum } = await loadRum()
    await startRum(config)
    const error = Object.assign(new Error('server failed'), { digest: 'abc' })

    await reportError(error)
    await reportError('plain value')

    expect(datadogRum.addError).toHaveBeenNthCalledWith(1, error, {
      source: 'nextjs-error-boundary',
      digest: 'abc',
    })
    expect(datadogRum.addError).toHaveBeenNthCalledWith(2, 'plain value', {
      source: 'nextjs-error-boundary',
    })
  })

  it('keeps the app running when the SDK fails to start', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    datadogRum.init.mockImplementation(() => {
      throw new Error('bad config')
    })
    const { reportError, startRum } = await loadRum()

    await expect(startRum(config)).resolves.toBeUndefined()
    await reportError(new Error('boom'))

    expect(warn).toHaveBeenCalled()
    expect(datadogRum.addError).not.toHaveBeenCalled()
  })
})
