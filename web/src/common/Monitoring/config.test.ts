import { describe, expect, it } from 'vitest'

import { RUM_DEFAULTS, readRumConfig } from './config'

const required = {
  HEIMDALL_DD_RUM_APPLICATION_ID: 'app-id',
  HEIMDALL_DD_RUM_CLIENT_TOKEN: 'pub-token',
}

describe('readRumConfig', () => {
  it('is off when no variable is set', () => {
    expect(readRumConfig({})).toBeNull()
  })

  it.each([
    ['only the application id', { HEIMDALL_DD_RUM_APPLICATION_ID: 'app-id' }],
    ['only the client token', { HEIMDALL_DD_RUM_CLIENT_TOKEN: 'pub-token' }],
    [
      'blank values',
      {
        HEIMDALL_DD_RUM_APPLICATION_ID: '  ',
        HEIMDALL_DD_RUM_CLIENT_TOKEN: '',
      },
    ],
    [
      'optional settings without credentials',
      { HEIMDALL_DD_RUM_SITE: 'datadoghq.eu', HEIMDALL_DD_RUM_ENV: 'prod' },
    ],
  ])('is off with %s', (_, env) => {
    expect(readRumConfig(env)).toBeNull()
  })

  it('uses private defaults when only the credentials are set', () => {
    expect(readRumConfig(required)).toEqual({
      applicationId: 'app-id',
      clientToken: 'pub-token',
      site: RUM_DEFAULTS.site,
      service: RUM_DEFAULTS.service,
      env: undefined,
      version: undefined,
      sessionSampleRate: 100,
      sessionReplaySampleRate: 0,
      defaultPrivacyLevel: 'mask',
    })
  })

  it('reads every optional setting', () => {
    expect(
      readRumConfig({
        ...required,
        HEIMDALL_DD_RUM_SITE: 'datadoghq.eu',
        HEIMDALL_DD_RUM_SERVICE: 'my-heimdall',
        HEIMDALL_DD_RUM_ENV: 'prod',
        HEIMDALL_DD_RUM_VERSION: '1.2.3',
        HEIMDALL_DD_RUM_SESSION_SAMPLE_RATE: '25',
        HEIMDALL_DD_RUM_SESSION_REPLAY_SAMPLE_RATE: '5.5',
        HEIMDALL_DD_RUM_DEFAULT_PRIVACY_LEVEL: 'mask-user-input',
      }),
    ).toEqual({
      applicationId: 'app-id',
      clientToken: 'pub-token',
      site: 'datadoghq.eu',
      service: 'my-heimdall',
      env: 'prod',
      version: '1.2.3',
      sessionSampleRate: 25,
      sessionReplaySampleRate: 5.5,
      defaultPrivacyLevel: 'mask-user-input',
    })
  })

  it.each(['abc', '-1', '101', 'Infinity'])(
    'falls back to the default sample rates for %s',
    (rate) => {
      const config = readRumConfig({
        ...required,
        HEIMDALL_DD_RUM_SESSION_SAMPLE_RATE: rate,
        HEIMDALL_DD_RUM_SESSION_REPLAY_SAMPLE_RATE: rate,
      })

      expect(config?.sessionSampleRate).toBe(100)
      expect(config?.sessionReplaySampleRate).toBe(0)
    },
  )

  it('falls back to full masking for an unknown privacy level', () => {
    expect(
      readRumConfig({
        ...required,
        HEIMDALL_DD_RUM_DEFAULT_PRIVACY_LEVEL: 'everything',
      })?.defaultPrivacyLevel,
    ).toBe('mask')
  })

  it('reads process.env by default', () => {
    const before = { ...process.env }
    Object.assign(process.env, required)
    try {
      expect(readRumConfig()?.applicationId).toBe('app-id')
    } finally {
      delete process.env.HEIMDALL_DD_RUM_APPLICATION_ID
      delete process.env.HEIMDALL_DD_RUM_CLIENT_TOKEN
      Object.assign(process.env, before)
    }
  })
})
